package notifications

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/session"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
	"github.com/bana-io/samsung-flow-go-linux/internal/uuidutil"
)

// CallEvent represents an incoming or ended phone call alert.
type CallEvent struct {
	IsRinging  bool   `json:"isRinging"`
	IsVideo    bool   `json:"isVideo"`
	Name       string `json:"name"`
	Number     string `json:"number"`
	NumberType string `json:"numberType"`
	IconPath   string `json:"iconPath,omitempty"`
}

// AlarmEvent represents a phone alarm alert that can be dismissed or snoozed from PC.
type AlarmEvent struct {
	IsAlerting  bool   `json:"isAlerting"`
	Name        string `json:"name"`
	Time        string `json:"time"`
	SnoozeAvail bool   `json:"snoozeAvailable"`
}

// MMSAttachment stores decoded MMS media metadata inside NotificationRecord.MMSJSON.
type MMSAttachment struct {
	Type            int    `json:"type"`
	FileName        string `json:"fileName"`
	DisplayFileName string `json:"displayFileName"`
	Text            string `json:"text,omitempty"`
}

// Config configures the Notification, Call, Alarm, Reply, and Mute Manager.
type Config struct {
	Repo              *store.Repository
	FlowKeys          *store.FlowKeyManager
	ImagesDir         string
	Notifier          DesktopNotifier
	SendMessage       func(msg session.FlowMessage) error
	PeerNotiVersion   func() int
	ShowMode          func() store.ShowNotificationMode
	DoNotDisturb      func() bool
	OnNotificationEvt func(uniqueID string)
	OnCallEvt         func(ev CallEvent)
	OnAlarmEvt        func(ev AlarmEvent)
}

// Manager processes incoming phone notifications, calls, alarms, inline replies, removals, and per-app mute.
type Manager struct {
	cfg       Config
	mu        sync.Mutex
	toastByID map[string]uint32
	callToast uint32
}

// NewManager constructs a Notification Manager.
func NewManager(cfg Config) *Manager {
	return &Manager{
		cfg:       cfg,
		toastByID: make(map[string]uint32),
	}
}

// HandleMessage routes incoming notification, reply failure, removal, call, and alarm commands.
func (m *Manager) HandleMessage(msg session.FlowMessage) {
	switch msg.Cmd {
	case session.CmdDeviceNotificationEvent:
		if msg.Body != nil && msg.Body.Notification != nil {
			m.handleNotificationPost(*msg.Body.Notification)
		}
	case session.CmdRemoveNotification:
		key := ""
		if msg.Body != nil && msg.Body.Notification != nil {
			key = msg.Body.Notification.Key
		}
		m.handleRemoteRemove(key)
	case session.CmdReplyFailed:
		if msg.Body != nil && msg.Body.Notification != nil {
			m.handleReplyFailed(*msg.Body.Notification)
		}
	case session.CmdCall:
		if msg.Body != nil && msg.Body.Call != nil {
			m.handleCall(*msg.Body.Call)
		}
	case session.CmdAlarm:
		if msg.Body != nil && msg.Body.Alarm != nil {
			m.handleAlarm(*msg.Body.Alarm)
		}
	}
}

func (m *Manager) handleNotificationPost(src session.NotificationDataContract) {
	ticks := src.Ticks
	if ticks <= 0 {
		ticks = time.Now().UnixMilli()
	}

	appName := strings.TrimSpace(src.ApplicationName)
	// Knox Portal quirk from UnknownApplicationNotificationParsingElement
	if (appName == "" || strings.EqualFold(appName, "none")) && src.PackageName == "com.sds.mms.ui" {
		appName = "Knox Portal"
	}
	if appName == "" {
		appName = src.PackageName
	}

	tag := src.Tag
	if src.FlowKey != "" && m.cfg.FlowKeys != nil {
		tag = m.cfg.FlowKeys.GetOrAssignTag(src.FlowKey)
	}
	if tag == "" {
		tag = fmt.Sprintf("%d", ticks)
	}

	group := src.Group
	if group == "" && src.Key != "" {
		parts := strings.Split(src.Key, "|")
		group = parts[len(parts)-1]
	}
	if group == "" || group == store.GroupFlowHistory {
		group = src.PackageName
	}

	iconPath := ResolveOrSaveIcon(m.cfg.ImagesDir, src.Icon, src.IconHashCode, ticks)
	profilePath := ResolveOrSaveIcon(m.cfg.ImagesDir, src.LargeIcon, src.LargeIconHashCode, ticks)
	smallPath := ResolveOrSaveIcon(m.cfg.ImagesDir, src.SmallIcon, src.SmallIconHashCode, ticks)
	attachPath := ResolveOrSaveIcon(m.cfg.ImagesDir, src.AttachImage, src.AttachImageHashCode, ticks)

	if iconPath == "" && smallPath != "" {
		if profilePath == "" {
			iconPath = ComposeSmallIconOnCircle(smallPath, src.NotificationColor)
		} else {
			iconPath = smallPath
		}
	}

	isAlarmOff := src.IsAlarmOff != nil && *src.IsAlarmOff
	alarmSupport := src.IsReplyEnable && (m.cfg.PeerNotiVersion == nil || m.cfg.PeerNotiVersion() >= session.NotificationAlarmMinVersion)

	mmsJSON := m.parseMMSAttachments(src.MMSContents, ticks)

	uid := uuidutil.NewV4()
	rec := store.NotificationRecord{
		UniqueID:             uid,
		Category:             store.NotificationCategory(src.Type),
		PackageName:          src.PackageName,
		AppDisplayName:       appName,
		GroupName:            group,
		Tag:                  tag,
		Key:                  src.Key,
		FlowKey:              src.FlowKey,
		DeviceType:           1,
		Title:                firstNonEmpty(src.Title, src.Sender, appName),
		Content:              src.Text,
		Sender:               src.Sender,
		PhoneNumber:          src.PhoneNumber,
		Ticks:                ticks,
		Count:                max(src.Count, 1),
		IsRead:               false,
		IsMine:               false,
		IsChat:               src.IsChat || src.IsReplyEnable,
		IsReplyEnable:        src.IsReplyEnable,
		NotificationAlarmSup: alarmSupport,
		IsAlarmOff:           isAlarmOff,
		IconPath:             iconPath,
		ProfileImagePath:     profilePath,
		AttachImagePath:      attachPath,
		MMSJSON:              mmsJSON,
	}

	showMode := store.ShowNotificationsAll
	if m.cfg.ShowMode != nil {
		showMode = m.cfg.ShowMode()
	}
	if showMode != store.ShowNotificationsBannerOnly && m.cfg.Repo != nil {
		_ = m.cfg.Repo.UpsertNotification(rec)
	}

	// Toast suppression rules matching ToastNotificationParsingElement:
	// Quiet (suppress banner) if (!hasSound && !hasVibrate) || DoNotDisturb || isAlarmOff || CenterOnly
	isQuiet := (!src.HasSound && !src.HasVibrate) || isAlarmOff || (m.cfg.DoNotDisturb != nil && m.cfg.DoNotDisturb())
	if !isQuiet && showMode != store.ShowNotificationsCenterOnly && m.cfg.Notifier != nil {
		silent := !src.HasSound && src.HasVibrate
		avatar := firstNonEmpty(profilePath, iconPath)
		summary := fmt.Sprintf("%s — %s", appName, rec.Title)
		tid := m.cfg.Notifier.Notify(avatar, summary, rec.Content, silent)
		if tid != 0 && src.Key != "" {
			m.mu.Lock()
			m.toastByID[src.Key] = tid
			m.mu.Unlock()
		}
	}

	if m.cfg.OnNotificationEvt != nil {
		m.cfg.OnNotificationEvt(uid)
	}
}

func (m *Manager) parseMMSAttachments(items []session.MMSContentContract, ticks int64) string {
	if len(items) == 0 {
		return ""
	}
	var out []MMSAttachment
	for i, it := range items {
		ct := strings.ToLower(strings.TrimSpace(it.ContentsType))
		att := MMSAttachment{
			DisplayFileName: it.ContentsFileName,
		}
		switch {
		case strings.HasPrefix(ct, "image/"):
			att.Type = 1
		case strings.HasPrefix(ct, "video/"):
			att.Type = 2
		case strings.HasPrefix(ct, "audio/"):
			att.Type = 3
		case strings.Contains(ct, "vcard"):
			att.Type = 4
		case strings.Contains(ct, "calendar"):
			att.Type = 5
		default:
			att.Type = 6
		}
		if it.ContentsString != "" && m.cfg.ImagesDir != "" {
			raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(it.ContentsString))
			if err == nil && len(raw) > 0 {
				if att.Type == 6 {
					att.Text = string(raw)
				} else {
					ext := filepath.Ext(it.ContentsFileName)
					if ext == "" {
						parts := strings.Split(ct, "/")
						ext = "." + parts[len(parts)-1]
					}
					fn := filepath.Join(m.cfg.ImagesDir, fmt.Sprintf("mms_%d_%d%s", ticks, i, ext))
					if os.WriteFile(fn, raw, 0o600) == nil {
						att.FileName = fn
					}
				}
			}
		}
		out = append(out, att)
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func (m *Manager) handleRemoteRemove(androidKey string) {
	if m.cfg.Repo != nil {
		_ = m.cfg.Repo.MarkRemovedByKey(androidKey)
	}
	if m.cfg.Notifier != nil {
		m.mu.Lock()
		if androidKey == "" {
			for k, id := range m.toastByID {
				m.cfg.Notifier.Close(id)
				delete(m.toastByID, k)
			}
		} else if id, ok := m.toastByID[androidKey]; ok {
			m.cfg.Notifier.Close(id)
			delete(m.toastByID, androidKey)
		}
		m.mu.Unlock()
	}
	if m.cfg.OnNotificationEvt != nil {
		m.cfg.OnNotificationEvt("")
	}
}

func (m *Manager) handleReplyFailed(src session.NotificationDataContract) {
	tag := src.Tag
	if tag == "" && src.FlowKey != "" && m.cfg.FlowKeys != nil {
		tag = m.cfg.FlowKeys.GetTag(src.FlowKey)
	}
	if tag != "" && m.cfg.Repo != nil {
		_ = m.cfg.Repo.MarkReplyFailed(tag)
	}
	if m.cfg.OnNotificationEvt != nil {
		m.cfg.OnNotificationEvt("")
	}
}

func (m *Manager) handleCall(call session.CallDataContract) {
	ringing := strings.EqualFold(call.CallState, "RINGING")
	iconPath := ""
	if ringing && call.UserIcon != "" {
		iconPath = ResolveOrSaveIcon(m.cfg.ImagesDir, call.UserIcon, 99991, time.Now().UnixMilli())
	}
	if m.cfg.Notifier != nil {
		m.mu.Lock()
		if ringing {
			caller := firstNonEmpty(call.Name, call.Number, "Unknown Caller")
			kind := "Incoming call"
			if call.VideoCallFlag {
				kind = "Incoming video call"
			}
			m.callToast = m.cfg.Notifier.Notify(iconPath, kind, fmt.Sprintf("%s (%s)", caller, call.Number), false)
		} else if m.callToast != 0 {
			m.cfg.Notifier.Close(m.callToast)
			m.callToast = 0
		}
		m.mu.Unlock()
	}
	if m.cfg.OnCallEvt != nil {
		m.cfg.OnCallEvt(CallEvent{
			IsRinging:  ringing,
			IsVideo:    call.VideoCallFlag,
			Name:       call.Name,
			Number:     call.Number,
			NumberType: call.NumberType,
			IconPath:   iconPath,
		})
	}
}

func (m *Manager) handleAlarm(alarm session.AlarmDataContract) {
	alerting := strings.EqualFold(alarm.AlarmStatus, "Alert")
	if alerting && m.cfg.Notifier != nil {
		label := firstNonEmpty(alarm.Name, "Alarm")
		m.cfg.Notifier.Notify("", "Phone Alarm — "+alarm.Time, label, false)
	}
	if m.cfg.OnAlarmEvt != nil {
		m.cfg.OnAlarmEvt(AlarmEvent{
			IsAlerting:  alerting,
			Name:        alarm.Name,
			Time:        firstNonEmpty(alarm.AlertTime, alarm.Time),
			SnoozeAvail: alarm.SnoozeAvail,
		})
	}
}

// SendReply sends an inline/chat reply to a notification thread (RecvReplyCommand) and appends it to SQLite.
func (m *Manager) SendReply(tag, group, packageName, appName, text string) (*store.NotificationRecord, error) {
	normalized := strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	if normalized == "" {
		return nil, errors.New("notifications: empty reply text")
	}
	flowKey := ""
	if m.cfg.FlowKeys != nil {
		flowKey = m.cfg.FlowKeys.GetFlowKey(tag)
	}
	if flowKey == "" {
		return nil, fmt.Errorf("notifications: unknown flowKey for thread tag %q", tag)
	}

	nowMs := time.Now().UnixMilli()
	msg := session.NewMessage(session.CmdReply, &session.FlowMessageBody{
		Notification: &session.NotificationDataContract{
			FlowKey:     flowKey,
			PackageName: packageName,
			Text:        normalized,
			Ticks:       nowMs,
			Group:       group,
			Tag:         tag,
		},
	})
	if err := m.cfg.SendMessage(msg); err != nil {
		return nil, err
	}

	rec := store.NotificationRecord{
		UniqueID:       uuidutil.NewV4(),
		Category:       store.CategoryReplyMessenger,
		PackageName:    packageName,
		AppDisplayName: appName,
		GroupName:      firstNonEmpty(group, packageName),
		Tag:            tag,
		FlowKey:        flowKey,
		Title:          "Me",
		Content:        normalized,
		Ticks:          nowMs,
		Count:          1,
		IsRead:         true,
		IsMine:         true,
		IsChat:         true,
		IsReplyEnable:  true,
	}
	if m.cfg.Repo != nil {
		_ = m.cfg.Repo.UpsertNotification(rec)
		_ = m.cfg.Repo.MarkThreadRead(tag)
	}
	if m.cfg.OnNotificationEvt != nil {
		m.cfg.OnNotificationEvt(rec.UniqueID)
	}
	return &rec, nil
}

// Dismiss sends RecvRemoveNotificationCommand for a single Android key (or all notifications when androidKey == "").
func (m *Manager) Dismiss(androidKey string) error {
	var body *session.FlowMessageBody
	if strings.TrimSpace(androidKey) != "" {
		body = &session.FlowMessageBody{
			Notification: &session.NotificationDataContract{Key: androidKey},
		}
	} else {
		body = &session.FlowMessageBody{}
	}
	if err := m.cfg.SendMessage(session.NewMessage(session.CmdRemoveNotification, body)); err != nil {
		return err
	}
	m.handleRemoteRemove(androidKey)
	return nil
}

// SetAppMute sends RecvRegisterNotificationAlarmCommand (v12+) to mute or unmute notifications from packageName.
func (m *Manager) SetAppMute(tag, packageName string, mute bool) error {
	flowKey := ""
	if m.cfg.FlowKeys != nil && tag != "" {
		flowKey = m.cfg.FlowKeys.GetFlowKey(tag)
	}
	msg := session.NewMessage(session.CmdRegisterNotificationAlarm, &session.FlowMessageBody{
		Notification: &session.NotificationDataContract{
			FlowKey:     flowKey,
			PackageName: packageName,
			IsAlarmOff:  &mute,
		},
	})
	if err := m.cfg.SendMessage(msg); err != nil {
		return err
	}
	if m.cfg.Repo != nil {
		_ = m.cfg.Repo.SetAppAlarmOff(packageName, mute)
	}
	if m.cfg.OnNotificationEvt != nil {
		m.cfg.OnNotificationEvt("")
	}
	return nil
}

// RespondAlarm sends DISMISS or SNOOZE for an active phone alarm.
func (m *Manager) RespondAlarm(snooze bool) error {
	action := "DISMISS"
	if snooze {
		action = "SNOOZE"
	}
	msg := session.FlowMessage{
		Cmd:     session.CmdAlarm,
		Body:    &session.FlowMessageBody{},
		Result:  action,
		Version: session.NotificationProtocolVersion,
	}
	return m.cfg.SendMessage(msg)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
