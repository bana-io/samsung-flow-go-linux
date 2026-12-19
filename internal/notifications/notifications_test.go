package notifications

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/session"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
)

type mockNotifier struct {
	nextID uint32
	shown  []string
	closed []uint32
}

func (m *mockNotifier) Notify(_, summary, body string, _ bool) uint32 {
	m.nextID++
	m.shown = append(m.shown, summary+": "+body)
	return m.nextID
}

func (m *mockNotifier) Close(id uint32) {
	m.closed = append(m.closed, id)
}

func samplePNGBase64() string {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img.Set(8, 8, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestNotificationsRepliesIconsCallsAndAlarms(t *testing.T) {
	paths := store.PathsInRoot(t.TempDir())
	_ = paths.EnsureDirs()
	repo, err := store.OpenRepository(paths.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	fkm, err := store.LoadFlowKeyManager(paths.FlowKeyFile)
	if err != nil {
		t.Fatal(err)
	}

	var sent []session.FlowMessage
	notifier := &mockNotifier{}

	mgr := NewManager(Config{
		Repo:            repo,
		FlowKeys:        fkm,
		ImagesDir:       paths.ImagesDir,
		Notifier:        notifier,
		SendMessage:     func(msg session.FlowMessage) error { sent = append(sent, msg); return nil },
		PeerNotiVersion: func() int { return 14 },
		ShowMode:        func() store.ShowNotificationMode { return store.ShowNotificationsAll },
		DoNotDisturb:    func() bool { return false },
	})

	b64Icon := samplePNGBase64()

	// 1. Post notification with smallIcon + Knox Portal quirk
	mgr.HandleMessage(session.NewMessage(session.CmdDeviceNotificationEvent, &session.FlowMessageBody{
		Notification: &session.NotificationDataContract{
			Type:              19,
			FlowKey:           "0|com.sds.mms.ui|alice",
			Key:               "0|com.sds.mms.ui|1|null|777",
			PackageName:       "com.sds.mms.ui",
			ApplicationName:   "none",
			Title:             "Alice",
			Text:              "Check this out",
			Ticks:             1700000001000,
			IsReplyEnable:     true,
			IsChat:            true,
			HasSound:          true,
			SmallIcon:         b64Icon,
			SmallIconHashCode: 4242,
			NotificationColor: -16744193,
		},
	}))

	// 2. Second notification reuses cached hashCode=4242 with empty SmallIcon Base64!
	mgr.HandleMessage(session.NewMessage(session.CmdDeviceNotificationEvent, &session.FlowMessageBody{
		Notification: &session.NotificationDataContract{
			Type:              19,
			FlowKey:           "0|com.sds.mms.ui|alice",
			Key:               "0|com.sds.mms.ui|1|null|778",
			PackageName:       "com.sds.mms.ui",
			ApplicationName:   "none",
			Title:             "Alice",
			Text:              "Second message",
			Ticks:             1700000002000,
			IsReplyEnable:     true,
			IsChat:            true,
			HasSound:          true,
			SmallIcon:         "",
			SmallIconHashCode: 4242,
		},
	}))

	list, err := repo.ListNotifications("messages", false, 20)
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 notifications, got %d (err=%v)", len(list), err)
	}
	if list[0].AppDisplayName != "Knox Portal" || list[0].IconPath == "" {
		t.Fatalf("expected Knox Portal and cached composite icon, got %+v", list[0])
	}
	if len(notifier.shown) != 2 {
		t.Fatalf("expected 2 desktop notifications, got %d", len(notifier.shown))
	}

	// 3. Send inline reply and test RecvReplyFailedCommand
	tag := list[0].Tag
	if _, err := mgr.SendReply(tag, list[0].GroupName, "com.sds.mms.ui", "Knox Portal", "Got it!\r\nThanks"); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].Cmd != session.CmdReply || sent[0].Body.Notification.Text != "Got it!\nThanks" {
		t.Fatalf("unexpected reply message: %+v", sent)
	}

	mgr.HandleMessage(session.NewMessage(session.CmdReplyFailed, &session.FlowMessageBody{
		Notification: &session.NotificationDataContract{
			FlowKey:       "0|com.sds.mms.ui|alice",
			IsReplyFailed: true,
		},
	}))
	thread, _ := repo.ListChatThread(tag)
	if len(thread) != 3 || !thread[2].IsReplyFailed {
		t.Fatalf("expected 3 thread messages with last marked IsReplyFailed, got %+v", thread)
	}

	// 4. Mute app, handle Call RINGING -> IDLE, and Snooze Alarm
	if err := mgr.SetAppMute(tag, "com.sds.mms.ui", true); err != nil {
		t.Fatal(err)
	}
	mgr.HandleMessage(session.NewMessage(session.CmdCall, &session.FlowMessageBody{
		Call: &session.CallDataContract{Name: "Bob", Number: "555-0100", CallState: "RINGING"},
	}))
	mgr.HandleMessage(session.NewMessage(session.CmdCall, &session.FlowMessageBody{
		Call: &session.CallDataContract{Name: "Bob", Number: "555-0100", CallState: "IDLE"},
	}))
	if len(notifier.closed) == 0 {
		t.Fatal("expected ended call to close active call notification")
	}

	if err := mgr.RespondAlarm(true); err != nil {
		t.Fatal(err)
	}
	if sent[len(sent)-1].Cmd != session.CmdAlarm || sent[len(sent)-1].Result != "SNOOZE" {
		t.Fatalf("expected SNOOZE alarm command, got %+v", sent[len(sent)-1])
	}
}
