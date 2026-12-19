package session

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
)

func TestFrameReassemblerFragmentedAndKeepAlives(t *testing.T) {
	rawKey, _ := crypto.RandomBytes(32)
	var key [32]byte
	copy(key[:], rawKey)

	ciph, err := NewFlowMessageCipher(key, 15)
	if err != nil {
		t.Fatal(err)
	}

	m1 := NewMessage(CmdHandshake, &FlowMessageBody{
		HdmiInfo: &HdmiInfoData{IsConnected: false},
	})
	m2 := NewMessage(CmdShareStart, &FlowMessageBody{
		ShareContents: []ShareContentData{{
			ContentType: ContentTypeText,
			ShareID:     "abc-123",
			TextInfo:    &TextInfoData{Body: "Hello Linux!"},
		}},
	})

	f1, err := EncodeFlowMessage(ciph, m1)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := EncodeFlowMessage(ciph, m2)
	if err != nil {
		t.Fatal(err)
	}

	// Coalesce: [0xFF,0xFD][f1][0xFF,0xFE][f2][0xFF,0xFD] and feed in tiny 7-byte fragments!
	var stream bytes.Buffer
	stream.Write(KeepAliveRecvBytes[:])
	stream.Write(f1)
	stream.Write(KeepAliveSendBytes[:])
	stream.Write(f2)
	stream.Write(KeepAliveRecvBytes[:])

	reasm := NewFrameReassembler(ciph)
	var got []FlowMessage
	data := stream.Bytes()
	for off := 0; off < len(data); off += 7 {
		end := off + 7
		if end > len(data) {
			end = len(data)
		}
		msgs, pErr := reasm.Push(data[off:end])
		if pErr != nil {
			t.Fatalf("Push failed at offset %d: %v", off, pErr)
		}
		got = append(got, msgs...)
	}
	if len(got) != 2 || got[0].Cmd != CmdHandshake || got[1].Cmd != CmdShareStart {
		t.Fatalf("expected 2 reassembled FlowMessages, got %+v", got)
	}
	if got[1].Body.ShareContents[0].TextInfo.Body != "Hello Linux!" {
		t.Fatalf("unexpected decoded body: %+v", got[1].Body.ShareContents[0])
	}
}

func TestSessionLifecycleHandshakeKeepAliveAndDeleteEnrollment(t *testing.T) {
	rawKey, _ := crypto.RandomBytes(32)
	var key [32]byte
	copy(key[:], rawKey)

	pcConn, phoneConn := net.Pipe()
	defer pcConn.Close()
	defer phoneConn.Close()

	phoneCiph, _ := NewFlowMessageCipher(key, 15)
	var sawKeepAlive atomic.Bool

	// Mock phone session peer
	go func() {
		reasm := NewFrameReassembler(phoneCiph)
		buf := make([]byte, 4096)
		n, err := phoneConn.Read(buf)
		if err != nil {
			return
		}
		msgs, _ := reasm.Push(buf[:n])
		if len(msgs) == 0 || msgs[0].Cmd != CmdHandshake {
			return
		}
		// Reply with Handshake (VERSION=14, HDMI=true)
		hsReply := FlowMessage{
			Cmd:     CmdHandshake,
			Version: 14,
			Body: &FlowMessageBody{
				HdmiInfo: &HdmiInfoData{IsConnected: true},
			},
		}
		enc, _ := EncodeFlowMessage(phoneCiph, hsReply)
		_, _ = phoneConn.Write(enc)

		// Read keepalive 0xFF 0xFE emitted by PC
		n, err = phoneConn.Read(buf)
		if err == nil && n == 2 && buf[0] == 0xFF && buf[1] == 0xFE {
			sawKeepAlive.Store(true)
			_, _ = phoneConn.Write(KeepAliveRecvBytes[:])
		}

		// Send DeleteEnrollment to terminate session cleanly
		delMsg, _ := EncodeFlowMessage(phoneCiph, NewMessage(CmdDeleteEnrollment, nil))
		_, _ = phoneConn.Write(delMsg)
	}()

	closedReason := make(chan CloseReason, 1)
	sess, err := Start(context.Background(), pcConn, Config{
		Local:             identity.LocalIdentity{DeviceID: "CAFE1234", BluetoothMAC: "11:22:33:44:55:66"},
		SessionKey:        key,
		TargetAuthVersion: 15,
		KeepAliveEnabled:  true,
		KeepAliveInterval: 60 * time.Millisecond,
		WatchdogTimeout:   1 * time.Second,
		HandshakeTimeout:  2 * time.Second,
		OnClosed: func(reason CloseReason, _ error) {
			closedReason <- reason
		},
	})
	if err != nil {
		t.Fatalf("Session.Start failed: %v", err)
	}
	if !sess.IsHdmiConnected() || !sess.IsDynamicIVAllowed() {
		t.Fatalf("expected HDMI=true and DynamicIV=true, got hdmi=%v ver=%d", sess.IsHdmiConnected(), sess.PeerVersion())
	}

	select {
	case reason := <-closedReason:
		if reason != CloseEnrollmentDeleted {
			t.Fatalf("expected CloseEnrollmentDeleted, got %v", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for session close")
	}
	if !sawKeepAlive.Load() {
		t.Fatal("expected PC session to emit 0xFF 0xFE keepalive")
	}
}

func TestRunReconnector(t *testing.T) {
	var attempts int
	err := RunReconnector(context.Background(), ReconnectOptions{
		IsBluetooth:   false,
		RetryInterval: 20 * time.Millisecond,
		MaxWindow:     2 * time.Second,
		MaxAttempts:   5,
		AttemptConnect: func(_ context.Context, attempt int) error {
			attempts = attempt
			if attempt < 3 {
				return errors.New("temporary network failure")
			}
			return nil
		},
	})
	if err != nil || attempts != 3 {
		t.Fatalf("RunReconnector: attempts=%d err=%v", attempts, err)
	}
}
