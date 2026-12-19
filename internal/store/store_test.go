package store

import (
	"encoding/hex"
	"os"
	"testing"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
)

func TestConfigStoreAndFlowKeyManager(t *testing.T) {
	paths := PathsInRoot(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	cs, err := LoadConfigStore(paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on settings.json, got %o", st.Mode().Perm())
	}

	rawKey, _ := crypto.RandomBytes(32)
	dev := PairedDevice{
		DeviceID:        "abcd1234",
		DeviceName:      "Galaxy S25",
		CustomName:      "My S25",
		DeviceType:      1,
		RemoteAddress:   "192.168.1.150",
		AuthKeyHex:      hex.EncodeToString(rawKey),
		ProtocolVersion: 15,
		IsClipboardOn:   true,
	}
	if err := cs.UpsertPairedDevice(dev); err != nil {
		t.Fatal(err)
	}
	found, ok := cs.FindPairedDevice("ABCD1234")
	if !ok || found.DisplayName() != "My S25" || !found.IsClipboardOn {
		t.Fatalf("unexpected FindPairedDevice: %+v, ok=%v", found, ok)
	}
	ak, err := found.AuthKey()
	if err != nil || hex.EncodeToString(ak[:]) != dev.AuthKeyHex {
		t.Fatalf("AuthKey decode failed: %v", err)
	}

	// FlowKeyManager persistence across reload
	fkm1, err := LoadFlowKeyManager(paths.FlowKeyFile)
	if err != nil {
		t.Fatal(err)
	}
	tag1 := fkm1.GetOrAssignTag("0|com.whatsapp|alice")
	tag2 := fkm1.GetOrAssignTag("0|com.telegram|bob")
	if tag1 != "1" || tag2 != "2" {
		t.Fatalf("unexpected tags %q, %q", tag1, tag2)
	}

	fkm2, err := LoadFlowKeyManager(paths.FlowKeyFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := fkm2.GetFlowKey("1"); got != "0|com.whatsapp|alice" {
		t.Fatalf("GetFlowKey(1) = %q", got)
	}
	if got := fkm2.GetOrAssignTag("0|com.signal|carol"); got != "3" {
		t.Fatalf("expected next tag 3 after reload, got %q", got)
	}
}

func TestRepositoryNotificationsAndFlowHistory(t *testing.T) {
	paths := PathsInRoot(t.TempDir())
	repo, err := OpenRepository(paths.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	// Insert Flow History multi-file record
	shareRec := NotificationRecord{
		UniqueID:            "share-uuid-1",
		Category:            CategoryFile,
		GroupName:           GroupFlowHistory,
		Tag:                 "100",
		Title:               "2 files",
		Ticks:               1000,
		IsMine:              true,
		ShareID:             "file-share-1",
		FileSize:            3000,
		FileTransferStatus:  FileStatusSending,
		IsMultiFileTransfer: true,
		Files: []FileRecord{
			{ShareID: "file-share-1", FileName: "a.jpg", FileSize: 1000, FileTransferStatus: FileStatusSending},
			{ShareID: "file-share-2", FileName: "b.jpg", FileSize: 2000, FileTransferStatus: FileStatusWaitingToSend},
		},
	}
	if err := repo.UpsertNotification(shareRec); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateFileStatus("file-share-1", FileStatusSendCompleted, 1000, "/tmp/a.jpg"); err != nil {
		t.Fatal(err)
	}

	hist, err := repo.ListFlowHistory(50)
	if err != nil || len(hist) != 1 || len(hist[0].Files) != 2 {
		t.Fatalf("ListFlowHistory unexpected: %+v, err=%v", hist, err)
	}
	if hist[0].Files[0].FileTransferStatus != FileStatusSendCompleted || hist[0].Files[0].LocalPath != "/tmp/a.jpg" {
		t.Fatalf("UpdateFileStatus not reflected in child file: %+v", hist[0].Files[0])
	}

	// Insert Chat & Call notifications
	if err := repo.UpsertNotification(NotificationRecord{
		UniqueID:       "noti-msg-1",
		Category:       CategoryReplyMessenger,
		PackageName:    "com.whatsapp",
		AppDisplayName: "WhatsApp",
		GroupName:      "whatsapp",
		Tag:            "1",
		Key:            "0|com.whatsapp|1",
		FlowKey:        "0|com.whatsapp|thread1",
		Title:          "Alice",
		Content:        "Hey!",
		Ticks:          2000,
		IsChat:         true,
		IsReplyEnable:  true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertNotification(NotificationRecord{
		UniqueID:       "noti-reply-1",
		Category:       CategoryReplyMessenger,
		PackageName:    "com.whatsapp",
		AppDisplayName: "WhatsApp",
		GroupName:      "whatsapp",
		Tag:            "1",
		Content:        "Hi Alice!",
		Ticks:          2500,
		IsMine:         true,
		IsChat:         true,
	}); err != nil {
		t.Fatal(err)
	}

	if err := repo.MarkReplyFailed("1"); err != nil {
		t.Fatal(err)
	}
	thread, err := repo.ListChatThread("1")
	if err != nil || len(thread) != 2 || !thread[1].IsReplyFailed {
		t.Fatalf("ListChatThread unexpected: %+v, err=%v", thread, err)
	}

	msgsOnly, err := repo.ListNotifications("messages", false, 50)
	if err != nil || len(msgsOnly) != 2 {
		t.Fatalf("expected 2 message notifications, got %d (err=%v)", len(msgsOnly), err)
	}

	if err := repo.MarkRemovedByKey("0|com.whatsapp|1"); err != nil {
		t.Fatal(err)
	}
	active, err := repo.ListNotifications("all", false, 50)
	if err != nil || len(active) != 1 {
		t.Fatalf("expected 1 active notification after removal, got %d", len(active))
	}

	// Verify cascade delete removes FileData rows
	if err := repo.DeleteByUniqueIDs([]string{"share-uuid-1"}); err != nil {
		t.Fatal(err)
	}
	histAfter, err := repo.ListFlowHistory(50)
	if err != nil || len(histAfter) != 0 {
		t.Fatalf("expected empty FlowHistory after delete, got %d", len(histAfter))
	}
}
