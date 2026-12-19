package store

import (
	"fmt"
	"strings"

	"github.com/bana-io/samsung-flow-go-linux/internal/sqlite"
)

// NotificationCategory matches Samsung.SamsungFlow.Notification.NotificationCategory.
type NotificationCategory int

const (
	CategoryUnknown        NotificationCategory = -1
	CategorySystem         NotificationCategory = 0
	CategoryMessage        NotificationCategory = 1
	CategoryGeneral        NotificationCategory = 3
	CategoryReplyMessage   NotificationCategory = 10
	CategoryReplyMessenger NotificationCategory = 19
	CategoryMessageText    NotificationCategory = 22
	CategoryMissedCall     NotificationCategory = 28
	CategoryRemoved        NotificationCategory = 99
	CategoryIncomingCall   NotificationCategory = 100
	CategoryAlarm          NotificationCategory = 101
	CategoryURL            NotificationCategory = 102
	CategoryText           NotificationCategory = 103
	CategoryFile           NotificationCategory = 104
	CategoryInformation    NotificationCategory = 105
	CategoryDeviceStatus   NotificationCategory = 106
)

// FileShareStatus matches Samsung.SamsungFlow.Notification.FileShareStatus.
type FileShareStatus int

const (
	FileStatusNone             FileShareStatus = -1
	FileStatusWaitingToSend    FileShareStatus = 0
	FileStatusSending          FileShareStatus = 1
	FileStatusWaitingToReceive FileShareStatus = 2
	FileStatusReceiving        FileShareStatus = 3
	FileStatusSendFailed       FileShareStatus = 4
	FileStatusSendCompleted    FileShareStatus = 5
	FileStatusSendCanceled     FileShareStatus = 6
	FileStatusReceiveFailed    FileShareStatus = 7
	FileStatusReceiveCompleted FileShareStatus = 8
	FileStatusReceiveCanceled  FileShareStatus = 9
	FileStatusWaitingTextURL   FileShareStatus = 10
)

const GroupFlowHistory = "Defer"

// NotificationRecord mirrors NotificationData in Notifications.db.
type NotificationRecord struct {
	UniqueID             string               `json:"uniqueId"`
	Category             NotificationCategory `json:"category"`
	PackageName          string               `json:"packageName"`
	AppDisplayName       string               `json:"appDisplayName"`
	GroupName            string               `json:"group"`
	Tag                  string               `json:"tag"`
	Key                  string               `json:"key"`
	FlowKey              string               `json:"flowKey"`
	DeviceType           int                  `json:"deviceType"`
	Title                string               `json:"title"`
	Content              string               `json:"content"`
	Sender               string               `json:"sender"`
	PhoneNumber          string               `json:"phoneNumber"`
	Ticks                int64                `json:"ticks"` // Unix milliseconds
	Count                int                  `json:"count"`
	IsRead               bool                 `json:"isRead"`
	IsMine               bool                 `json:"isMine"`
	IsChat               bool                 `json:"isChat"`
	IsReplyEnable        bool                 `json:"isReplyEnable"`
	IsReplyFailed        bool                 `json:"isReplyFailed"`
	IsRemovedFromPhone   bool                 `json:"isRemovedFromPhone"`
	NotificationAlarmSup bool                 `json:"notificationAlarmSupport"`
	IsAlarmOff           bool                 `json:"isAlarmOff"`
	IconPath             string               `json:"iconPath"`
	ProfileImagePath     string               `json:"profileImagePath"`
	AttachImagePath      string               `json:"attachImagePath"`
	MMSJSON              string               `json:"mmsJson,omitempty"`
	URL                  string               `json:"url,omitempty"`
	OGTitle              string               `json:"ogTitle,omitempty"`
	OGDescription        string               `json:"ogDescription,omitempty"`
	ShareID              string               `json:"shareId,omitempty"`
	FileSize             int64                `json:"fileSize"`
	CompletedFileSize    int64                `json:"completedFileSize"`
	FileTransferStatus   FileShareStatus      `json:"fileTransferStatus"`
	LocalFilePath        string               `json:"localFilePath,omitempty"`
	IsFolderTransfer     bool                 `json:"isFolderTransfer"`
	IsMultiFileTransfer  bool                 `json:"isMultiFileTransfer"`
	Files                []FileRecord         `json:"files,omitempty"`
}

// FileRecord mirrors FileData in Notifications.db (1-to-many child of NotificationRecord).
type FileRecord struct {
	ID                 int64           `json:"id"`
	NotificationDataID string          `json:"notificationDataId"`
	ShareID            string          `json:"shareId"`
	ParentShareID      string          `json:"parentShareId"`
	FileName           string          `json:"fileName"`
	RelativeFilePath   string          `json:"relativeFilePath"`
	LocalPath          string          `json:"localPath"`
	FileSize           int64           `json:"fileSize"`
	CompletedFileSize  int64           `json:"completedFileSize"`
	FileTransferStatus FileShareStatus `json:"fileTransferStatus"`
	IVString           string          `json:"ivString,omitempty"`
}

// Repository manages persistent Flow History, Notifications, Chat Threads, and File Transfer items in SQLite.
type Repository struct {
	db *sqlite.DB
}

// OpenRepository opens Notifications.db and runs schema migrations.
func OpenRepository(dbPath string) (*Repository, error) {
	db, err := sqlite.Open(dbPath)
	if err != nil {
		return nil, err
	}
	r := &Repository{db: db}
	if err := r.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return r, nil
}

// Close closes the underlying SQLite database.
func (r *Repository) Close() error {
	return r.db.Close()
}

func (r *Repository) migrate() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS NotificationData (
	UniqueID TEXT PRIMARY KEY,
	NotiCategory INTEGER NOT NULL DEFAULT -1,
	PackageName TEXT NOT NULL DEFAULT '',
	AppDisplayName TEXT NOT NULL DEFAULT '',
	GroupName TEXT NOT NULL DEFAULT '',
	Tag TEXT NOT NULL DEFAULT '',
	Key TEXT NOT NULL DEFAULT '',
	FlowKey TEXT NOT NULL DEFAULT '',
	DeviceType INTEGER NOT NULL DEFAULT 1,
	Title TEXT NOT NULL DEFAULT '',
	Content TEXT NOT NULL DEFAULT '',
	Sender TEXT NOT NULL DEFAULT '',
	PhoneNumber TEXT NOT NULL DEFAULT '',
	Ticks INTEGER NOT NULL DEFAULT 0,
	Count INTEGER NOT NULL DEFAULT 1,
	IsRead INTEGER NOT NULL DEFAULT 0,
	IsMine INTEGER NOT NULL DEFAULT 0,
	IsChat INTEGER NOT NULL DEFAULT 0,
	IsReplyEnable INTEGER NOT NULL DEFAULT 0,
	IsReplyFailed INTEGER NOT NULL DEFAULT 0,
	IsRemovedFromPhone INTEGER NOT NULL DEFAULT 0,
	NotificationAlarmSupport INTEGER NOT NULL DEFAULT 0,
	IsAlarmOff INTEGER NOT NULL DEFAULT 0,
	IconPath TEXT NOT NULL DEFAULT '',
	ProfileImagePath TEXT NOT NULL DEFAULT '',
	AttachImagePath TEXT NOT NULL DEFAULT '',
	SerializedMMSDataList TEXT NOT NULL DEFAULT '',
	Url TEXT NOT NULL DEFAULT '',
	OgTitle TEXT NOT NULL DEFAULT '',
	OgDescription TEXT NOT NULL DEFAULT '',
	ShareID TEXT NOT NULL DEFAULT '',
	FileSize INTEGER NOT NULL DEFAULT 0,
	CompletedFileSize INTEGER NOT NULL DEFAULT 0,
	FileTransferStatus INTEGER NOT NULL DEFAULT -1,
	LocalFilePath TEXT NOT NULL DEFAULT '',
	IsFolderTransfer INTEGER NOT NULL DEFAULT 0,
	IsMultiFileTransfer INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_noti_group_ticks ON NotificationData(GroupName, Ticks DESC);
CREATE INDEX IF NOT EXISTS idx_noti_key ON NotificationData(Key);
CREATE INDEX IF NOT EXISTS idx_noti_tag ON NotificationData(Tag);
CREATE INDEX IF NOT EXISTS idx_noti_shareid ON NotificationData(ShareID);

CREATE TABLE IF NOT EXISTS FileData (
	Id INTEGER PRIMARY KEY AUTOINCREMENT,
	NotificationDataId TEXT NOT NULL,
	ShareID TEXT NOT NULL DEFAULT '',
	ParentShareId TEXT NOT NULL DEFAULT '',
	FileName TEXT NOT NULL DEFAULT '',
	RelativeFilePath TEXT NOT NULL DEFAULT '',
	LocalPath TEXT NOT NULL DEFAULT '',
	FileSize INTEGER NOT NULL DEFAULT 0,
	CompletedFileSize INTEGER NOT NULL DEFAULT 0,
	FileTransferStatus INTEGER NOT NULL DEFAULT -1,
	IvString TEXT NOT NULL DEFAULT '',
	FOREIGN KEY(NotificationDataId) REFERENCES NotificationData(UniqueID) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_file_noti_id ON FileData(NotificationDataId);
CREATE INDEX IF NOT EXISTS idx_file_share_id ON FileData(ShareID);
`
	return r.db.Exec(ddl)
}

// UpsertNotification inserts or replaces a NotificationRecord and its child FileRecords atomically.
func (r *Repository) UpsertNotification(rec NotificationRecord) error {
	return r.db.Tx(func(exec func(string, ...any) error) error {
		err := exec(`
INSERT OR REPLACE INTO NotificationData (
	UniqueID, NotiCategory, PackageName, AppDisplayName, GroupName, Tag, Key, FlowKey,
	DeviceType, Title, Content, Sender, PhoneNumber, Ticks, Count,
	IsRead, IsMine, IsChat, IsReplyEnable, IsReplyFailed, IsRemovedFromPhone,
	NotificationAlarmSupport, IsAlarmOff, IconPath, ProfileImagePath, AttachImagePath,
	SerializedMMSDataList, Url, OgTitle, OgDescription, ShareID,
	FileSize, CompletedFileSize, FileTransferStatus, LocalFilePath, IsFolderTransfer, IsMultiFileTransfer
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);`,
			rec.UniqueID, int(rec.Category), rec.PackageName, rec.AppDisplayName, rec.GroupName, rec.Tag, rec.Key, rec.FlowKey,
			rec.DeviceType, rec.Title, rec.Content, rec.Sender, rec.PhoneNumber, rec.Ticks, rec.Count,
			rec.IsRead, rec.IsMine, rec.IsChat, rec.IsReplyEnable, rec.IsReplyFailed, rec.IsRemovedFromPhone,
			rec.NotificationAlarmSup, rec.IsAlarmOff, rec.IconPath, rec.ProfileImagePath, rec.AttachImagePath,
			rec.MMSJSON, rec.URL, rec.OGTitle, rec.OGDescription, rec.ShareID,
			rec.FileSize, rec.CompletedFileSize, int(rec.FileTransferStatus), rec.LocalFilePath, rec.IsFolderTransfer, rec.IsMultiFileTransfer,
		)
		if err != nil {
			return err
		}
		if len(rec.Files) > 0 {
			if err := exec(`DELETE FROM FileData WHERE NotificationDataId = ?;`, rec.UniqueID); err != nil {
				return err
			}
			for _, f := range rec.Files {
				if err := exec(`
INSERT INTO FileData (
	NotificationDataId, ShareID, ParentShareId, FileName, RelativeFilePath, LocalPath,
	FileSize, CompletedFileSize, FileTransferStatus, IvString
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);`,
					rec.UniqueID, f.ShareID, f.ParentShareID, f.FileName, f.RelativeFilePath, f.LocalPath,
					f.FileSize, f.CompletedFileSize, int(f.FileTransferStatus), f.IVString,
				); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

const selectNotificationCols = `
UniqueID, NotiCategory, PackageName, AppDisplayName, GroupName, Tag, Key, FlowKey,
DeviceType, Title, Content, Sender, PhoneNumber, Ticks, Count,
IsRead, IsMine, IsChat, IsReplyEnable, IsReplyFailed, IsRemovedFromPhone,
NotificationAlarmSupport, IsAlarmOff, IconPath, ProfileImagePath, AttachImagePath,
SerializedMMSDataList, Url, OgTitle, OgDescription, ShareID,
FileSize, CompletedFileSize, FileTransferStatus, LocalFilePath, IsFolderTransfer, IsMultiFileTransfer`

func scanNotificationRow(row *sqlite.Row) NotificationRecord {
	return NotificationRecord{
		UniqueID:             row.String(0),
		Category:             NotificationCategory(row.Int(1)),
		PackageName:          row.String(2),
		AppDisplayName:       row.String(3),
		GroupName:            row.String(4),
		Tag:                  row.String(5),
		Key:                  row.String(6),
		FlowKey:              row.String(7),
		DeviceType:           row.Int(8),
		Title:                row.String(9),
		Content:              row.String(10),
		Sender:               row.String(11),
		PhoneNumber:          row.String(12),
		Ticks:                row.Int64(13),
		Count:                row.Int(14),
		IsRead:               row.Bool(15),
		IsMine:               row.Bool(16),
		IsChat:               row.Bool(17),
		IsReplyEnable:        row.Bool(18),
		IsReplyFailed:        row.Bool(19),
		IsRemovedFromPhone:   row.Bool(20),
		NotificationAlarmSup: row.Bool(21),
		IsAlarmOff:           row.Bool(22),
		IconPath:             row.String(23),
		ProfileImagePath:     row.String(24),
		AttachImagePath:      row.String(25),
		MMSJSON:              row.String(26),
		URL:                  row.String(27),
		OGTitle:              row.String(28),
		OGDescription:        row.String(29),
		ShareID:              row.String(30),
		FileSize:             row.Int64(31),
		CompletedFileSize:    row.Int64(32),
		FileTransferStatus:   FileShareStatus(row.Int(33)),
		LocalFilePath:        row.String(34),
		IsFolderTransfer:     row.Bool(35),
		IsMultiFileTransfer:  row.Bool(36),
	}
}

// ListFlowHistory returns shared stream items (GroupName == "Defer") in chronological order (oldest -> newest) with child files.
func (r *Repository) ListFlowHistory(limit int) ([]NotificationRecord, error) {
	if limit <= 0 {
		limit = 200
	}
	var items []NotificationRecord
	err := r.db.Query(
		fmt.Sprintf(`SELECT %s FROM NotificationData WHERE GroupName = ? ORDER BY Ticks ASC LIMIT ?;`, selectNotificationCols),
		[]any{GroupFlowHistory, limit},
		func(row *sqlite.Row) error {
			items = append(items, scanNotificationRow(row))
			return nil
		},
	)
	if err != nil {
		return nil, err
	}
	for i := range items {
		files, fErr := r.listFilesForNotification(items[i].UniqueID)
		if fErr != nil {
			return nil, fErr
		}
		items[i].Files = files
	}
	return items, nil
}

// ListNotifications returns phone notifications (GroupName != "Defer"), optionally filtered by category group ("all", "messages", "calls", "other").
func (r *Repository) ListNotifications(filter string, includeRemoved bool, limit int) ([]NotificationRecord, error) {
	if limit <= 0 {
		limit = 200
	}
	var conds []string
	var args []any
	conds = append(conds, "GroupName != ?")
	args = append(args, GroupFlowHistory)
	if !includeRemoved {
		conds = append(conds, "IsRemovedFromPhone = 0")
	}
	switch strings.ToLower(strings.TrimSpace(filter)) {
	case "messages":
		conds = append(conds, "(IsChat = 1 OR NotiCategory IN (1, 10, 19, 22))")
	case "calls":
		conds = append(conds, "NotiCategory IN (28, 100)")
	case "other":
		conds = append(conds, "IsChat = 0 AND NotiCategory NOT IN (1, 10, 19, 22, 28, 100)")
	}
	args = append(args, limit)
	query := fmt.Sprintf(`SELECT %s FROM NotificationData WHERE %s ORDER BY Ticks DESC LIMIT ?;`,
		selectNotificationCols, strings.Join(conds, " AND "))

	var out []NotificationRecord
	err := r.db.Query(query, args, func(row *sqlite.Row) error {
		out = append(out, scanNotificationRow(row))
		return nil
	})
	return out, err
}

// ListChatThread returns all messages belonging to a conversation Tag in chronological order.
func (r *Repository) ListChatThread(tag string) ([]NotificationRecord, error) {
	var out []NotificationRecord
	err := r.db.Query(
		fmt.Sprintf(`SELECT %s FROM NotificationData WHERE GroupName != ? AND Tag = ? ORDER BY Ticks ASC;`, selectNotificationCols),
		[]any{GroupFlowHistory, tag},
		func(row *sqlite.Row) error {
			out = append(out, scanNotificationRow(row))
			return nil
		},
	)
	return out, err
}

// MarkRemovedByKey marks notifications matching androidKey (or all notifications if androidKey == "") as IsRemovedFromPhone=1.
func (r *Repository) MarkRemovedByKey(androidKey string) error {
	if strings.TrimSpace(androidKey) == "" {
		return r.db.Exec(`UPDATE NotificationData SET IsRemovedFromPhone = 1 WHERE GroupName != ?;`, GroupFlowHistory)
	}
	return r.db.Exec(`UPDATE NotificationData SET IsRemovedFromPhone = 1 WHERE Key = ?;`, androidKey)
}

// MarkReplyFailed marks a sent reply bubble as failed so the UI can offer Resend.
func (r *Repository) MarkReplyFailed(tag string) error {
	return r.db.Exec(`
UPDATE NotificationData
SET IsReplyFailed = 1
WHERE UniqueID = (
	SELECT UniqueID FROM NotificationData
	WHERE Tag = ? AND IsMine = 1
	ORDER BY Ticks DESC LIMIT 1
);`, tag)
}

// SetAppAlarmOff updates the mute state for all notifications from packageName.
func (r *Repository) SetAppAlarmOff(packageName string, isAlarmOff bool) error {
	return r.db.Exec(`UPDATE NotificationData SET IsAlarmOff = ? WHERE PackageName = ?;`, isAlarmOff, packageName)
}

// MarkThreadRead marks all notifications in a Tag thread as read.
func (r *Repository) MarkThreadRead(tag string) error {
	return r.db.Exec(`UPDATE NotificationData SET IsRead = 1 WHERE Tag = ?;`, tag)
}

// UpdateFileStatus updates progress and completion path for a file shareID across both FileData and parent NotificationData.
func (r *Repository) UpdateFileStatus(shareID string, status FileShareStatus, completedBytes int64, localPath string) error {
	return r.db.Tx(func(exec func(string, ...any) error) error {
		if localPath != "" {
			if err := exec(`UPDATE FileData SET FileTransferStatus = ?, CompletedFileSize = ?, LocalPath = ? WHERE ShareID = ?;`,
				int(status), completedBytes, localPath, shareID); err != nil {
				return err
			}
			return exec(`UPDATE NotificationData SET FileTransferStatus = ?, CompletedFileSize = ?, LocalFilePath = ? WHERE ShareID = ?;`,
				int(status), completedBytes, localPath, shareID)
		}
		if err := exec(`UPDATE FileData SET FileTransferStatus = ?, CompletedFileSize = ? WHERE ShareID = ?;`,
			int(status), completedBytes, shareID); err != nil {
			return err
		}
		return exec(`UPDATE NotificationData SET FileTransferStatus = ?, CompletedFileSize = ? WHERE ShareID = ?;`,
			int(status), completedBytes, shareID)
	})
}

// UpdateOGMetadata updates OpenGraph preview fields on a URL share bubble.
func (r *Repository) UpdateOGMetadata(uniqueID, title, description, url string) error {
	return r.db.Exec(`UPDATE NotificationData SET OgTitle = ?, OgDescription = ?, Url = ? WHERE UniqueID = ?;`,
		title, description, url, uniqueID)
}

// DeleteByUniqueIDs deletes records by UniqueID (cascading to FileData).
func (r *Repository) DeleteByUniqueIDs(ids []string) error {
	return r.db.Tx(func(exec func(string, ...any) error) error {
		for _, id := range ids {
			if err := exec(`DELETE FROM NotificationData WHERE UniqueID = ?;`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Repository) listFilesForNotification(notiID string) ([]FileRecord, error) {
	var out []FileRecord
	err := r.db.Query(`
SELECT Id, NotificationDataId, ShareID, ParentShareId, FileName, RelativeFilePath, LocalPath,
       FileSize, CompletedFileSize, FileTransferStatus, IvString
FROM FileData WHERE NotificationDataId = ? ORDER BY Id ASC;`,
		[]any{notiID},
		func(row *sqlite.Row) error {
			out = append(out, FileRecord{
				ID:                 row.Int64(0),
				NotificationDataID: row.String(1),
				ShareID:            row.String(2),
				ParentShareID:      row.String(3),
				FileName:           row.String(4),
				RelativeFilePath:   row.String(5),
				LocalPath:          row.String(6),
				FileSize:           row.Int64(7),
				CompletedFileSize:  row.Int64(8),
				FileTransferStatus: FileShareStatus(row.Int(9)),
				IVString:           row.String(10),
			})
			return nil
		},
	)
	return out, err
}
