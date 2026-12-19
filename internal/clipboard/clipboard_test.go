package clipboard

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/session"
)

type memClipboard struct {
	mu     sync.Mutex
	texts  []string
	images [][]byte
}

func (m *memClipboard) SetText(s string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.texts = append(m.texts, s)
	return nil
}

func (m *memClipboard) SetImagePNG(b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.images = append(m.images, append([]byte(nil), b...))
	return nil
}

func TestClipboardSyncTextImageAndLoopPrevention(t *testing.T) {
	rawKey, _ := crypto.RandomBytes(32)
	var sessKey [32]byte
	copy(sessKey[:], rawKey)

	outMsgs := make(chan session.FlowMessage, 16)
	sysClip := &memClipboard{}
	imgEventCh := make(chan Event, 4)

	ctrl := NewController(Config{
		WorkDir:            t.TempDir(),
		SystemClip:         sysClip,
		SendMessage:        func(msg session.FlowMessage) error { outMsgs <- msg; return nil },
		SessionKey:         func() [32]byte { return sessKey },
		IsDynamicIVAllowed: func() bool { return true },
		LocalBindIP:        func() string { return "127.0.0.1" },
		AcceptTimeout:      5 * time.Second,
		OnClipboardEvent: func(ev Event) {
			if ev.DataType == session.ClipTypeImage && ev.Direction == "incoming" {
				imgEventCh <- ev
			}
		},
	})
	defer ctrl.Stop(false)

	var phoneClipConn net.Conn
	defer func() {
		if phoneClipConn != nil {
			_ = phoneClipConn.Close()
		}
	}()

	// Mock phone accepts SocketServerOpened("CLIPBOARD") and connects
	startDone := make(chan error, 1)
	go func() {
		startDone <- ctrl.Start(context.Background())
	}()

	openMsg := <-outMsgs
	if openMsg.Cmd != session.CmdSocketServerOpened || openMsg.Body.SocketServerInfo.Type != session.SocketTypeClipboard {
		t.Fatalf("expected CLIPBOARD SocketServerOpened, got %+v", openMsg)
	}
	var err error
	phoneClipConn, err = net.Dial("tcp4", net.JoinHostPort(openMsg.Body.SocketServerInfo.Address, fmt.Sprintf("%d", openMsg.Body.SocketServerInfo.Port)))
	if err != nil {
		t.Fatal(err)
	}
	if err := <-startDone; err != nil {
		t.Fatal(err)
	}

	toggleMsg := <-outMsgs
	if toggleMsg.Cmd != session.CmdClipdataSync || !toggleMsg.Body.ClipboardSync.IsSync || toggleMsg.Body.ClipboardSync.Type != 0 {
		t.Fatalf("expected initial ClipdataSync toggle ON, got %+v", toggleMsg)
	}

	// 1. Incoming text from phone -> sets SystemClip, AND subsequent PushText with same text must be suppressed (loop prevention!)
	ctrl.HandleMessage(session.NewMessage(session.CmdClipdataSync, &session.FlowMessageBody{
		ClipboardSync: &session.ClipboardSyncDataContract{
			IsSync:   true,
			Type:     session.ClipTypeText,
			ClipData: "copied-on-phone",
		},
	}))
	if err := ctrl.PushText("copied-on-phone"); err != nil {
		t.Fatal(err)
	}
	select {
	case unexpected := <-outMsgs:
		t.Fatalf("loop prevention failed: echoed remote clipboard back to phone: %+v", unexpected)
	default:
	}

	// 2. Outgoing new text + PNG image from PC -> Phone
	if err := ctrl.PushText("copied-on-linux"); err != nil {
		t.Fatal(err)
	}
	txtOut := <-outMsgs
	if txtOut.Body.ClipboardSync.ClipData != "copied-on-linux" {
		t.Fatalf("unexpected outgoing text: %+v", txtOut)
	}

	samplePNG, _ := crypto.RandomBytes(32_000)
	go func() {
		_ = ctrl.PushImagePNG(samplePNG)
	}()
	imgMeta := <-outMsgs
	fi := imgMeta.Body.ClipboardSync.FileList[0]
	encBuf := make([]byte, fi.FileSize)
	if _, err := io.ReadFull(phoneClipConn, encBuf); err != nil {
		t.Fatal(err)
	}
	ctrDec, _ := crypto.NewAesCtrCipherDynamic(sessKey[:], fi.IVString, true)
	ctrDec.NewStream().XORKeyStream(encBuf, encBuf)
	if !bytes.Equal(encBuf, samplePNG) {
		t.Fatal("PC -> Phone clipboard PNG bytes mismatch")
	}

	// 3. Incoming PNG image from Phone -> PC
	inPNG, _ := crypto.RandomBytes(24_500)
	inIV, _ := crypto.GenerateIVString()
	ctrEnc, _ := crypto.NewAesCtrCipherDynamic(sessKey[:], inIV, true)
	encIn := make([]byte, len(inPNG))
	ctrEnc.NewStream().XORKeyStream(encIn, inPNG)

	ctrl.HandleMessage(session.NewMessage(session.CmdClipdataSync, &session.FlowMessageBody{
		ClipboardSync: &session.ClipboardSyncDataContract{
			IsSync: true,
			Type:   session.ClipTypeImage,
			FileList: []session.FileInfoData{{
				FileName: "PhoneClip.png",
				FileSize: int64(len(inPNG)),
				IVString: inIV,
			}},
		},
	}))
	_, _ = phoneClipConn.Write(encIn)

	select {
	case <-imgEventCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for incoming clipboard image")
	}
	sysClip.mu.Lock()
	gotImgs := len(sysClip.images)
	match := gotImgs == 1 && bytes.Equal(sysClip.images[0], inPNG)
	sysClip.mu.Unlock()
	if !match {
		t.Fatal("Phone -> PC clipboard PNG bytes mismatch")
	}
}
