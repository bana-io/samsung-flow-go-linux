package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
	"github.com/bana-io/samsung-flow-go-linux/internal/ipc"
	"github.com/bana-io/samsung-flow-go-linux/internal/notifications"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/auth"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/discovery"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/session"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
)

type noopNotifier struct{}

func (noopNotifier) Notify(_, _, _ string, _ bool) uint32 { return 1 }
func (noopNotifier) Close(_ uint32)                       {}

type noopClip struct{}

func (noopClip) SetText(_ string) error     { return nil }
func (noopClip) SetImagePNG(_ []byte) error { return nil }

func TestDaemonEndToEndPairSessionShareAndNotifications(t *testing.T) {
	paths := store.PathsInRoot(t.TempDir())
	svc, err := New(Options{
		Paths:      paths,
		Local:      &identity.LocalIdentity{DeviceID: "CAFE9999", DeviceName: "LINUX-BOX", BluetoothMAC: "11:22:33:44:55:66"},
		Notifier:   noopNotifier{},
		SystemClip: noopClip{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Verify single-instance guard rejects a second daemon on the same socket
	if _, dupErr := New(Options{Paths: paths, Notifier: noopNotifier{}, SystemClip: noopClip{}}); !errors.Is(dupErr, ipc.ErrDaemonAlreadyRunning) {
		t.Fatalf("expected ErrDaemonAlreadyRunning, got %v", dupErr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = svc.Run(ctx, false) }()

	// Start mock phone Auth + Notification TCP servers
	authLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer authLn.Close()
	notiLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer notiLn.Close()

	authPort := authLn.Addr().(*net.TCPAddr).Port
	notiPort := notiLn.Addr().(*net.TCPAddr).Port

	var phoneSessionKey [32]byte
	phoneReplyTextCh := make(chan string, 1)

	// Mock Phone goroutine
	go func() {
		ac, aErr := authLn.Accept()
		if aErr != nil {
			return
		}
		defer ac.Close()

		// v15 Step 1: RegisterCDF -> 0x0181
		f1, _ := auth.ReadFrame(ac)
		var req1 auth.RequestEnvelope
		_ = json.Unmarshal(f1.Payload, &req1)
		var b1 auth.RegisterRequestBody
		_ = json.Unmarshal([]byte(req1.Body), &b1)
		pcPubDER, _ := auth.DecodeBase64Field(b1.PublicKey)
		pcPub, _ := crypto.ParseP256SPKIPublicKey(pcPubDER)

		phoneKP, _ := crypto.GenerateP256KeyPair()
		remoteNonce, _ := crypto.RandomBytes(32)
		conf := crypto.ComputeV15Confirmation(remoteNonce, phoneKP.PublicKeyDER, pcPubDER)

		writePhoneResp(ac, auth.SubTagRegistrationPublicResponse, "", auth.StatusSuccess, auth.RegisterResponseBody{
			PublicKey: base64.StdEncoding.EncodeToString(phoneKP.PublicKeyDER),
			Challenge: base64.StdEncoding.EncodeToString(conf),
		})

		// v15 Step 2: RegisterNonce -> 0x0183
		_, _ = auth.ReadFrame(ac)
		writePhoneResp(ac, auth.SubTagRegistrationNonceResponse, "", auth.StatusSuccess, auth.RegisterResponseBody{
			Challenge: base64.StdEncoding.EncodeToString(remoteNonce),
		})

		// Bidirectional PIN confirm
		writePhoneResp(ac, auth.SubTagPinConfirmResponse, "", auth.StatusPinConfirmed, auth.PinConfirmBody{
			ConfirmPinResult: auth.ConfirmPinOK,
		})
		_, _ = auth.ReadFrame(ac)

		sec, _ := phoneKP.ComputeSharedSecret(pcPub)
		dk, sk := crypto.DeriveDeviceAndAuthKeys(sec)

		// AuthCDF -> AuthCDFResponse
		fAuth, _ := auth.ReadFrame(ac)
		var reqAuth auth.RequestEnvelope
		_ = json.Unmarshal(fAuth.Payload, &reqAuth)
		var bAuth auth.AuthCDFRequestBody
		_ = json.Unmarshal([]byte(reqAuth.Body), &bAuth)
		srvNonce, _ := auth.DecodeBase64Field(bAuth.SrvNonce)
		skNonce, _ := auth.DecodeBase64Field(bAuth.SkNonce)
		dkNonce, _ := auth.DecodeBase64Field(bAuth.DkNonce)
		srvHMAC := crypto.ComputeAuthSrvHMAC(sk[:], srvNonce, dkNonce, skNonce)
		wrappedPC, _ := auth.DecodeBase64Field(bAuth.SessionKey)
		pcSess, _ := crypto.UnwrapSessionKey(sk[:], wrappedPC)

		phoneRawSess, _ := crypto.RandomBytes(32)
		wrappedPhone, _ := crypto.WrapSessionKey(sk[:], phoneRawSess)
		dkHMAC := crypto.HMACSHA256(dk[:], srvHMAC, dkNonce)
		skHMAC := crypto.HMACSHA256(sk[:], dkHMAC, skNonce)
		copy(phoneSessionKey[:], crypto.DeriveFinalSessionKey(phoneRawSess, pcSess))

		writePhoneResp(ac, auth.SubTagAuthenticationResponse, "AuthCDFResponse", auth.StatusSuccess, auth.AuthCDFResponseBody{
			DkHMAC:          base64.StdEncoding.EncodeToString(dkHMAC),
			SkHMAC:          base64.StdEncoding.EncodeToString(skHMAC),
			SessionKey:      base64.StdEncoding.EncodeToString(wrappedPhone),
			ErrorCode:       0,
			IsEnrollRequest: true,
			NotiWiFiPortNum: notiPort,
		})

		// Accept Notification TCP connection
		nc, nErr := notiLn.Accept()
		if nErr != nil {
			return
		}
		defer nc.Close()
		ciph, _ := session.NewFlowMessageCipher(phoneSessionKey, 15)
		reasm := session.NewFrameReassembler(ciph)
		buf := make([]byte, 8192)

		for {
			n, rErr := nc.Read(buf)
			if rErr != nil {
				return
			}
			msgs, _ := reasm.Push(buf[:n])
			for _, m := range msgs {
				switch m.Cmd {
				case session.CmdHandshake:
					hs, _ := session.EncodeFlowMessage(ciph, session.NewMessage(session.CmdHandshake, &session.FlowMessageBody{
						HdmiInfo: &session.HdmiInfoData{IsConnected: false},
					}))
					_, _ = nc.Write(hs)

					// Immediately push a phone notification to PC!
					notiEvt, _ := session.EncodeFlowMessage(ciph, session.NewMessage(session.CmdDeviceNotificationEvent, &session.FlowMessageBody{
						Notification: &session.NotificationDataContract{
							Type:            19,
							FlowKey:         "0|org.telegram.messenger|chat1",
							Key:             "0|org.telegram.messenger|1|null|100",
							PackageName:     "org.telegram.messenger",
							ApplicationName: "Telegram",
							Title:           "Carol",
							Text:            "Ping from phone!",
							Ticks:           1700000100000,
							IsReplyEnable:   true,
							IsChat:          true,
						},
					}))
					_, _ = nc.Write(notiEvt)

				case session.CmdShareStart:
					ack, _ := session.EncodeFlowMessage(ciph, session.NewMessage(session.CmdSocketTransferCompleted, &session.FlowMessageBody{
						SocketTransferCompleted: &session.SocketTransferCompletedData{
							IsSuccess: true,
							ShareID:   m.Body.ShareContents[0].ShareID,
							IsSend:    false,
							RemainCnt: -1,
						},
					}))
					_, _ = nc.Write(ack)

				case session.CmdReply:
					phoneReplyTextCh <- m.Body.Notification.Text
				}
			}
		}
	}()

	// Connect IPC Client + Subscriber
	cli, err := ipc.Dial(svc.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	pinCh := make(chan string, 1)
	connectedCh := make(chan struct{}, 1)
	notiArrivedCh := make(chan struct{}, 4)

	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()
	go func() {
		_ = ipc.Subscribe(subCtx, svc.SocketPath(), func(ev ipc.Event) {
			switch ev.Event {
			case ipc.EventPINRequired:
				var p ipc.PINPromptPayload
				_ = json.Unmarshal(ev.Payload, &p)
				select {
				case pinCh <- p.PIN:
				default:
				}
			case ipc.EventStateChanged:
				var st ipc.DaemonState
				_ = json.Unmarshal(ev.Payload, &st)
				if st.State == ipc.StateConnected {
					select {
					case connectedCh <- struct{}{}:
					default:
					}
				}
			case ipc.EventNotificationsUpdated:
				select {
				case notiArrivedCh <- struct{}{}:
				default:
				}
			}
		})
	}()
	time.Sleep(50 * time.Millisecond)

	// 1. Trigger Pair over IPC -> confirm PIN -> wait for Connected!
	var st ipc.DaemonState
	if err := cli.Call(ctx, ipc.MethodPair, ipc.PairParams{
		Device: discovery.DiscoveredDevice{
			DeviceID:   "FEED1234",
			DeviceName: "Galaxy Fold",
			DeviceKind: discovery.DevicePhone,
			Address:    "127.0.0.1",
			AuthPort:   authPort,
			NotiPort:   notiPort,
			Transport:  "wifi",
		},
	}, &st); err != nil {
		t.Fatal(err)
	}

	select {
	case pin := <-pinCh:
		if pin == "" {
			t.Fatal("received empty PIN")
		}
		if err := cli.Call(ctx, ipc.MethodConfirmPIN, ipc.ConfirmPINParams{Accept: true}, nil); err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for EventPINRequired")
	}

	select {
	case <-connectedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for StateConnected")
	}

	// 2. Send text share over IPC and verify Flow History
	var sentRec store.NotificationRecord
	if err := cli.Call(ctx, ipc.MethodSendText, ipc.SendTextParams{Text: "Hello from samsung-flowd!"}, &sentRec); err != nil {
		t.Fatal(err)
	}

	var hist []store.NotificationRecord
	if err := cli.Call(ctx, ipc.MethodListHistory, ipc.ListParams{Limit: 20}, &hist); err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 || hist[0].Content != "Hello from samsung-flowd!" {
		t.Fatalf("unexpected IPC history: %+v", hist)
	}

	// 3. Wait for phone notification and reply over IPC
	select {
	case <-notiArrivedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for incoming phone notification")
	}

	var notis []store.NotificationRecord
	if err := cli.Call(ctx, ipc.MethodListNotifications, ipc.ListParams{Filter: "messages"}, &notis); err != nil {
		t.Fatal(err)
	}
	if len(notis) != 1 || notis[0].Title != "Carol" {
		t.Fatalf("unexpected IPC notifications: %+v", notis)
	}

	if err := cli.Call(ctx, ipc.MethodReply, ipc.ReplyParams{
		Tag:         notis[0].Tag,
		Group:       notis[0].GroupName,
		PackageName: notis[0].PackageName,
		AppName:     notis[0].AppDisplayName,
		Text:        "Pong from Linux!",
	}, nil); err != nil {
		t.Fatal(err)
	}

	select {
	case gotReply := <-phoneReplyTextCh:
		if gotReply != "Pong from Linux!" {
			t.Fatalf("unexpected reply text on phone: %q", gotReply)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for phone to receive reply")
	}

	// 4. Rename device & disconnect cleanly
	if err := cli.Call(ctx, ipc.MethodRenameDevice, ipc.RenameDeviceParams{DeviceID: "FEED1234", Name: "My Fold"}, &st); err != nil {
		t.Fatal(err)
	}
	if st.ActiveDevice == nil || st.ActiveDevice.DisplayName() != "My Fold" {
		t.Fatalf("expected renamed device My Fold, got %+v", st.ActiveDevice)
	}
	if err := cli.Call(ctx, ipc.MethodDisconnect, nil, &st); err != nil {
		t.Fatal(err)
	}
	if st.State != ipc.StateDisconnected {
		t.Fatalf("expected StateDisconnected, got %s", st.State)
	}

	_ = notifications.CallEvent{}
}

func writePhoneResp(conn net.Conn, subTag uint8, op string, status auth.StatusCode, body any) {
	inner, _ := json.Marshal(body)
	strBody, _ := json.Marshal(string(inner))
	_ = auth.WriteFrame(conn, subTag, auth.ResponseEnvelope{
		Op:         op,
		BodyRaw:    strBody,
		StatusCode: status,
		Version:    15,
		DeviceID:   "FEED1234",
		MACAddress: "AA:BB:CC:DD:EE:FF",
		DeviceName: "Galaxy Fold",
		DeviceType: 1,
	})
}
