package ipc

import (
	"encoding/json"

	"github.com/bana-io/samsung-flow-go-linux/internal/clipboard"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
	"github.com/bana-io/samsung-flow-go-linux/internal/notifications"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/discovery"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
	"github.com/bana-io/samsung-flow-go-linux/internal/transfer"
)

// ConnectionState describes the daemon's current lifecycle phase.
type ConnectionState string

const (
	StateDisconnected ConnectionState = "disconnected"
	StateScanning     ConnectionState = "scanning"
	StatePairing      ConnectionState = "pairing"
	StateConnecting   ConnectionState = "connecting"
	StateConnected    ConnectionState = "connected"
	StateReconnecting ConnectionState = "reconnecting"
)

// IPC RPC Method names.
const (
	MethodSubscribe         = "subscribe"
	MethodStatus            = "status"
	MethodScan              = "scan"
	MethodPair              = "pair"
	MethodConfirmPIN        = "confirm_pin"
	MethodConnect           = "connect"
	MethodDisconnect        = "disconnect"
	MethodRenameDevice      = "rename_device"
	MethodDeregisterDevice  = "deregister_device"
	MethodUpdateSettings    = "update_settings"
	MethodListHistory       = "list_history"
	MethodSendText          = "send_text"
	MethodSendFiles         = "send_files"
	MethodCancelTransfer    = "cancel_transfer"
	MethodDeleteRecords     = "delete_records"
	MethodListNotifications = "list_notifications"
	MethodListThread        = "list_thread"
	MethodReply             = "reply"
	MethodDismissNoti       = "dismiss_notification"
	MethodSetAppMute        = "set_app_mute"
	MethodRespondAlarm      = "respond_alarm"
	MethodSetClipboardSync  = "set_clipboard_sync"
	MethodPushClipboard     = "push_clipboard"
)

// IPC Server -> Client Event types.
const (
	EventStateChanged         = "state_changed"
	EventPINRequired          = "pin_required"
	EventHistoryUpdated       = "history_updated"
	EventTransferProgress     = "transfer_progress"
	EventNotificationsUpdated = "notifications_updated"
	EventCall                 = "call_event"
	EventAlarm                = "alarm_event"
	EventClipboard            = "clipboard_event"
)

// Request is a single line-delimited JSON RPC request sent by a client over daemon.sock.
type Request struct {
	ID     uint64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is a single line-delimited JSON RPC response sent by samsung-flowd.
type Response struct {
	ID     uint64          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Event is an asynchronous notification pushed to subscribed clients.
type Event struct {
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// DaemonState is a complete snapshot of samsung-flowd's state for UI initialization and updates.
type DaemonState struct {
	State           ConnectionState        `json:"state"`
	ActiveDevice    *store.PairedDevice    `json:"activeDevice,omitempty"`
	Transport       string                 `json:"transport,omitempty"`
	IsClipboardOn   bool                   `json:"isClipboardOn"`
	IsDoNotDisturb  bool                   `json:"isDoNotDisturb"`
	IsHdmiConnected bool                   `json:"isHdmiConnected"`
	PendingPIN      string                 `json:"pendingPin,omitempty"`
	PendingPeerName string                 `json:"pendingPeerName,omitempty"`
	LastError       string                 `json:"lastError,omitempty"`
	Local           identity.LocalIdentity `json:"local"`
	Settings        store.SettingsData     `json:"settings"`
}

type ScanParams struct {
	DurationMs int `json:"durationMs,omitempty"`
}

type ScanResult struct {
	Devices []discovery.DiscoveredDevice `json:"devices"`
}

type PairParams struct {
	Device discovery.DiscoveredDevice `json:"device"`
}

type ConfirmPINParams struct {
	Accept bool `json:"accept"`
}

type ConnectParams struct {
	DeviceID string `json:"deviceId,omitempty"`
}

type RenameDeviceParams struct {
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
}

type DeviceIDParams struct {
	DeviceID string `json:"deviceId"`
}

type UpdateSettingsParams struct {
	ConnectionType      *store.ConnectionType       `json:"connectionType,omitempty"`
	ShowNotifications   *store.ShowNotificationMode `json:"showNotifications,omitempty"`
	DisplayMode         *store.DisplayMode          `json:"displayMode,omitempty"`
	IncomingFolder      *string                     `json:"incomingFolder,omitempty"`
	SendWithEnter       *bool                       `json:"sendWithEnter,omitempty"`
	BlockClipboardToast *bool                       `json:"blockClipboardToast,omitempty"`
	DoNotDisturb        *bool                       `json:"doNotDisturb,omitempty"`
}

type ListParams struct {
	Filter         string `json:"filter,omitempty"`
	IncludeRemoved bool   `json:"includeRemoved,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

type ThreadParams struct {
	Tag string `json:"tag"`
}

type SendTextParams struct {
	Text string `json:"text"`
}

type SendFilesParams struct {
	Paths []string `json:"paths"`
}

type CancelTransferParams struct {
	TargetID string `json:"targetId"`
}

type DeleteRecordsParams struct {
	UniqueIDs []string `json:"uniqueIds"`
}

type ReplyParams struct {
	Tag         string `json:"tag"`
	Group       string `json:"group"`
	PackageName string `json:"packageName"`
	AppName     string `json:"appName"`
	Text        string `json:"text"`
}

type DismissParams struct {
	Key string `json:"key"` // empty = dismiss all
}

type MuteAppParams struct {
	Tag         string `json:"tag"`
	PackageName string `json:"packageName"`
	Mute        bool   `json:"mute"`
}

type RespondAlarmParams struct {
	Snooze bool `json:"snooze"`
}

type SetClipboardParams struct {
	Enabled bool `json:"enabled"`
}

type PushClipboardParams struct {
	Text     string `json:"text,omitempty"`
	ImagePNG []byte `json:"imagePng,omitempty"`
}

type PINPromptPayload struct {
	PIN        string `json:"pin"`
	DeviceName string `json:"deviceName"`
}

// Compile-time references for payload types used across IPC events.
var (
	_ = transfer.ProgressEvent{}
	_ = notifications.CallEvent{}
	_ = notifications.AlarmEvent{}
	_ = clipboard.Event{}
)
