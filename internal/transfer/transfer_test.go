package transfer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/session"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
)

func TestTextURLAndBidirectionalFileTransfer(t *testing.T) {
	paths := store.PathsInRoot(t.TempDir())
	_ = paths.EnsureDirs()
	repo, err := store.OpenRepository(paths.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	incomingDir := filepath.Join(t.TempDir(), "incoming")
	rawKey, _ := crypto.RandomBytes(32)
	var sessKey [32]byte
	copy(sessKey[:], rawKey)

	outMsgs := make(chan session.FlowMessage, 32)
	doneCh := make(chan string, 8)

	mgr := NewManager(Config{
		Repo:               repo,
		SendMessage:        func(msg session.FlowMessage) error { outMsgs <- msg; return nil },
		SessionKey:         func() [32]byte { return sessKey },
		IsDynamicIVAllowed: func() bool { return true },
		PeerNotiVersion:    func() int { return 14 },
		LocalBindIP:        func() string { return "127.0.0.1" },
		IncomingFolder:     func() string { return incomingDir },
		AcceptTimeout:      5 * time.Second,
		BarrierTimeout:     5 * time.Second,
		OnProgress: func(ev ProgressEvent) {
			if ev.Status == store.FileStatusSendCompleted || ev.Status == store.FileStatusReceiveCompleted {
				doneCh <- ev.ShareID
			}
		},
	})
	defer mgr.Close()

	// 1. Outgoing URL share + remainCnt=-1 ACK
	urlRec, err := mgr.SendTextOrURL(context.Background(), "https://www.samsung.com/my/apps/samsung-flow")
	if err != nil {
		t.Fatal(err)
	}
	msg1 := <-outMsgs
	if msg1.Cmd != session.CmdShareStart || msg1.Body.ShareContents[0].ContentType != session.ContentTypeURL {
		t.Fatalf("expected URL ShareStart, got %+v", msg1)
	}
	mgr.HandleMessage(context.Background(), session.NewMessage(session.CmdSocketTransferCompleted, &session.FlowMessageBody{
		SocketTransferCompleted: &session.SocketTransferCompletedData{
			IsSuccess: true,
			ShareID:   urlRec.ShareID,
			IsSend:    false,
			RemainCnt: -1,
		},
	}))

	// 2. Outgoing Folder transfer (PC -> Mock Phone)
	srcFolder := filepath.Join(t.TempDir(), "TripPhotos")
	_ = os.MkdirAll(filepath.Join(srcFolder, "Day1"), 0o755)
	wantOutData, _ := crypto.RandomBytes(600_123) // > 512KB chunk size!
	_ = os.WriteFile(filepath.Join(srcFolder, "Day1", "beach.bin"), wantOutData, 0o644)

	var (
		phoneGotBytes []byte
		phoneGotName  string
		wg            sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		var shareItem session.ShareContentData
		var dataConn, checkConn net.Conn
		defer func() {
			if dataConn != nil {
				_ = dataConn.Close()
			}
			if checkConn != nil {
				_ = checkConn.Close()
			}
		}()

		for {
			m := <-outMsgs
			switch m.Cmd {
			case session.CmdShareStart:
				shareItem = m.Body.ShareContents[0]
				phoneGotName = shareItem.FileInfo.FileName
			case session.CmdSocketServerOpened:
				info := m.Body.SocketServerInfo
				addr := net.JoinHostPort(info.Address, fmt.Sprintf("%d", info.Port))
				c, dErr := net.Dial("tcp4", addr)
				if dErr != nil {
					t.Errorf("phone dial %s: %v", info.Type, dErr)
					return
				}
				if info.Type == session.SocketTypeFileShare {
					dataConn = c
				} else {
					checkConn = c
				}
			case session.CmdSocketTransferStart:
				st := m.Body.SocketTransferStart
				mgr.HandleMessage(context.Background(), session.NewMessage(session.CmdSocketTransferStart, &session.FlowMessageBody{
					SocketTransferStart: &session.SocketTransferStartData{
						ShareID:   st.ShareID,
						Offset:    0,
						RemainCnt: st.RemainCnt,
					},
				}))
				raw := make([]byte, shareItem.FileInfo.FileSize)
				if _, rErr := io.ReadFull(dataConn, raw); rErr != nil {
					t.Errorf("phone read file bytes: %v", rErr)
					return
				}
				ctr, _ := crypto.NewAesCtrCipherDynamic(sessKey[:], shareItem.FileInfo.IVString, true)
				ctr.NewStream().XORKeyStream(raw, raw)
				phoneGotBytes = raw
			case session.CmdSocketTransferCompleted:
				comp := m.Body.SocketTransferCompleted
				mgr.HandleMessage(context.Background(), session.NewMessage(session.CmdSocketTransferCompleted, &session.FlowMessageBody{
					SocketTransferCompleted: &session.SocketTransferCompletedData{
						IsSuccess: true,
						ShareID:   comp.ShareID,
						IsSend:    false,
						RemainCnt: comp.RemainCnt,
					},
				}))
				return
			}
		}
	}()

	outRec, err := mgr.SendFiles(context.Background(), []string{srcFolder})
	if err != nil {
		t.Fatal(err)
	}
	wg.Wait()

	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for outgoing file completion")
	}
	if phoneGotName != "TripPhotos/Day1/beach.bin" {
		t.Fatalf("expected forward-slash folder relative path, got %q", phoneGotName)
	}
	if !bytes.Equal(phoneGotBytes, wantOutData) {
		t.Fatalf("decrypted outgoing file mismatch (got %d bytes, want %d)", len(phoneGotBytes), len(wantOutData))
	}
	_ = outRec

	// 3. Incoming File transfer WITH path-traversal sanitization (Mock Phone -> PC)
	wantInData, _ := crypto.RandomBytes(120_000)
	inIV, _ := crypto.GenerateIVString()
	inShareID := "incoming-share-42"

	mgr.HandleMessage(context.Background(), session.NewMessage(session.CmdShareStart, &session.FlowMessageBody{
		ShareContents: []session.ShareContentData{{
			ContentType: session.ContentTypeFile,
			ShareID:     inShareID,
			FileInfo: &session.FileInfoData{
				FileName: "../../notes/hello.txt",
				FileSize: int64(len(wantInData)),
				IVString: inIV,
			},
		}},
	}))

	// Mock phone connects to PC's dual listeners and streams AES-CTR bytes
	var inDataConn, inCheckConn net.Conn
	for inDataConn == nil || inCheckConn == nil {
		m := <-outMsgs
		if m.Cmd == session.CmdSocketServerOpened {
			info := m.Body.SocketServerInfo
			c, dErr := net.Dial("tcp4", net.JoinHostPort(info.Address, fmt.Sprintf("%d", info.Port)))
			if dErr != nil {
				t.Fatal(dErr)
			}
			if info.Type == session.SocketTypeFileShare {
				inDataConn = c
			} else {
				inCheckConn = c
			}
		}
	}
	defer inDataConn.Close()
	defer inCheckConn.Close()

	// Phone sends SocketTransferStart
	mgr.HandleMessage(context.Background(), session.NewMessage(session.CmdSocketTransferStart, &session.FlowMessageBody{
		SocketTransferStart: &session.SocketTransferStartData{ShareID: inShareID, Offset: 0, RemainCnt: 0},
	}))
	// Wait for PC's SocketTransferStart reply
	startReply := <-outMsgs
	if startReply.Cmd != session.CmdSocketTransferStart {
		t.Fatalf("expected PC SocketTransferStart, got %s", startReply.Cmd)
	}

	ctrIn, _ := crypto.NewAesCtrCipherDynamic(sessKey[:], inIV, true)
	encIn := make([]byte, len(wantInData))
	ctrIn.NewStream().XORKeyStream(encIn, wantInData)
	if _, err := inDataConn.Write(encIn); err != nil {
		t.Fatal(err)
	}

	// Wait for PC's SocketTransferCompleted and reply
	compReply := <-outMsgs
	if compReply.Cmd != session.CmdSocketTransferCompleted {
		t.Fatalf("expected PC SocketTransferCompleted, got %s", compReply.Cmd)
	}
	mgr.HandleMessage(context.Background(), session.NewMessage(session.CmdSocketTransferCompleted, &session.FlowMessageBody{
		SocketTransferCompleted: &session.SocketTransferCompletedData{IsSuccess: true, ShareID: inShareID, IsSend: true, RemainCnt: 0},
	}))

	select {
	case id := <-doneCh:
		if id != inShareID {
			t.Fatalf("unexpected completed shareID %q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for incoming file completion")
	}

	savedBytes, err := os.ReadFile(filepath.Join(incomingDir, "notes", "hello.txt"))
	if err != nil {
		t.Fatalf("expected sanitized file at incoming/notes/hello.txt: %v", err)
	}
	if !bytes.Equal(savedBytes, wantInData) {
		t.Fatal("incoming decrypted file bytes mismatch")
	}
}
