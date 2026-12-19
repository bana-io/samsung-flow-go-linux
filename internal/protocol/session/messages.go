package session

const (
	NotificationProtocolVersion    = 14
	MinNotificationProtocolVersion = 9
	DynamicIVMinVersion            = 14
	MultiFileMinVersion            = 13
	NotificationAlarmMinVersion    = 12
	AckTextURLMinVersion           = 10

	// Wire CMD strings — note Samsung Flow uses "Recv*Command" in BOTH directions!
	CmdHandshake                 = "RecvHandshakeCommand"
	CmdAlarm                     = "RecvAlarmCommand"
	CmdCall                      = "RecvCallCommand"
	CmdDeviceNotificationEvent   = "RecvDeviceNotificationEventCommand"
	CmdReply                     = "RecvReplyCommand"
	CmdReplyFailed               = "RecvReplyFailedCommand"
	CmdRemoveNotification        = "RecvRemoveNotificationCommand"
	CmdSessionExpired            = "RecvSessionExpiredCommand"
	CmdDeleteEnrollment          = "RecvDeleteEnrollmentCommand"
	CmdWidiStartMember           = "RecvWidiStartMemberCommand"
	CmdWidiStartOwner            = "RecvWidiStartOwnerCommand"
	CmdWidiStopMember            = "RecvWidiStopMemberCommand"
	CmdWidiStopOwner             = "RecvWidiStopOwnerCommand"
	CmdWidiStatusChanged         = "RecvWidiStatusChangedCommand"
	CmdMirroringControl          = "RecvMirroringControlCommand"
	CmdAuthConfigInfo            = "RecvAuthConfigInfoCommand"
	CmdDynamicLock               = "RecvDynamicLockCommand"
	CmdShareStart                = "RecvShareStartCommand"
	CmdShareStop                 = "RecvShareStopCommand"
	CmdSocketServerOpened        = "RecvSocketServerOpenedCommand"
	CmdSocketTransferStart       = "RecvSocketTransferStartCommand"
	CmdSocketTransferCompleted   = "RecvSocketTransferCompletedCommand"
	CmdHdmiInfo                  = "RecvHdmiInfoCommand"
	CmdClipdataSync              = "RecvClipdataSyncCommand"
	CmdDragStart                 = "RecvDragStartCommand"
	CmdSMPInfo                   = "RecvSMPInfoCommand"
	CmdRegisterNotificationAlarm = "RecvRegisterNotificationAlarmCommand"
	CmdHotspotControl            = "RecvHotspotControlCommand"
	CmdHotspotInfo               = "RecvHotspotInfoCommand"
)

// SocketServerType strings used in SocketServerInfoData.Type.
const (
	SocketTypeFileShare      = "FILE_SHARE"
	SocketTypeFileShareCheck = "FILE_SHARE_CONNECTION_CHECK"
	SocketTypeClipboard      = "CLIPBOARD"
)

// ContentType strings used in ShareContentData.ContentType.
const (
	ContentTypeText = "TEXT"
	ContentTypeURL  = "URL"
	ContentTypeFile = "FILE"
	ContentTypeDrop = "DROP"
)

// ClipboardDataType values used in ClipboardSyncDataContract.Type.
const (
	ClipTypeStateToggle = 0
	ClipTypeText        = 1
	ClipTypeImage       = 2
	ClipTypeHTML        = 4
)

// FlowMessage is the top-level JSON envelope encrypted inside every 10-byte framed packet on the Notification channel.
type FlowMessage struct {
	Cmd     string           `json:"CMD"`
	Body    *FlowMessageBody `json:"BODY,omitempty"`
	Result  string           `json:"RESULT,omitempty"`
	Version int              `json:"VERSION"`
}

// NewMessage constructs a FlowMessage with VERSION = 14.
func NewMessage(cmd string, body *FlowMessageBody) FlowMessage {
	return FlowMessage{
		Cmd:     cmd,
		Body:    body,
		Version: NotificationProtocolVersion,
	}
}

// FlowMessageBody holds command-specific data contracts (matching EmitDefaultValue = false via omitempty).
type FlowMessageBody struct {
	AuthConfigInfo          *AuthConfigInfoData          `json:"authConfigInfoData,omitempty"`
	RemoteDevice            *RemoteDeviceData            `json:"remoteDeviceData,omitempty"`
	HdmiInfo                *HdmiInfoData                `json:"hdmiInfoData,omitempty"`
	ShareContents           []ShareContentData           `json:"shareContentsDataList,omitempty"`
	SocketServerInfo        *SocketServerInfoData        `json:"socketServerInfoData,omitempty"`
	SocketTransferStart     *SocketTransferStartData     `json:"socketTransferStartData,omitempty"`
	SocketTransferCompleted *SocketTransferCompletedData `json:"socketTransferCompletedData,omitempty"`
	Notification            *NotificationDataContract    `json:"notificationData,omitempty"`
	Call                    *CallDataContract            `json:"callData,omitempty"`
	Alarm                   *AlarmDataContract           `json:"alarmData,omitempty"`
	ClipboardSync           *ClipboardSyncDataContract   `json:"clipboardSyncData,omitempty"`
	DragStart               *DragStartDataContract       `json:"dragStartData,omitempty"`
	MirroringInfo           *MirroringInfoDataContract   `json:"mirroringInfoData,omitempty"`
	WidiStatusInfo          *WidiStatusInfoDataContract  `json:"widiStatusInfoData,omitempty"`
}

// AuthConfigInfoData exchanges authentication/unlock capabilities during Handshake.
type AuthConfigInfoData struct {
	MACAddress             string `json:"MACAddress"`
	IsGearAvailable        bool   `json:"isGearAvailable"`
	GearMACAddress         string `json:"GearMACAddress"`
	IsBioAuthAvailable     bool   `json:"isBioAuthAvailable"`
	IsDynamicLockAvailable bool   `json:"isDynamicLockAvailable"`
	IsGearPopupNeed        bool   `json:"isGearPopupNeed"`
}

// RemoteDeviceData identifies the peer during Handshake.
type RemoteDeviceData struct {
	DeviceID   string `json:"deviceID"`
	MACAddress string `json:"MACAddress"`
}

// HdmiInfoData reports whether HDMI / Samsung DeX is active on the phone.
type HdmiInfoData struct {
	IsConnected bool `json:"isConnected"`
}

// MousePoint represents screen coordinates for drag-and-drop shares.
type MousePoint struct {
	X float64 `json:"X"`
	Y float64 `json:"Y"`
}

// ShareContentData describes one shared Text, URL, File, or Drop item inside RecvShareStartCommand.
type ShareContentData struct {
	ContentType    string        `json:"contentType"`
	TextInfo       *TextInfoData `json:"textInfoData,omitempty"`
	FileInfo       *FileInfoData `json:"fileInfoData,omitempty"`
	ShareID        string        `json:"shareId"`
	ParentID       string        `json:"parentId,omitempty"`
	IsSyncContents bool          `json:"isSyncContents"`
	LastMousePoint *MousePoint   `json:"lastMousePoint,omitempty"`
}

// TextInfoData carries shared plain text or URL payload.
type TextInfoData struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// FileInfoData carries file metadata and per-file AES-CTR IV (v14+).
type FileInfoData struct {
	FileName string `json:"fileName"`
	FileSize int64  `json:"fileSize"`
	FileURI  string `json:"fileUri,omitempty"`
	IVString string `json:"ivString,omitempty"`
}

// SocketServerInfoData announces a PC TCP listener IP and port for FILE_SHARE, FILE_SHARE_CONNECTION_CHECK, or CLIPBOARD.
type SocketServerInfoData struct {
	Type    string `json:"type"`
	Address string `json:"address"`
	Port    int    `json:"port"`
}

// SocketTransferStartData synchronizes the start and byte resume offset of a single file over Socket 1.
type SocketTransferStartData struct {
	ShareID   string `json:"share_id"`
	Offset    int64  `json:"offset"`
	RemainCnt int    `json:"remainCnt"`
}

// SocketTransferCompletedData acknowledges completion of a file (remainCnt >= 0) or Text/URL share (remainCnt == -1).
type SocketTransferCompletedData struct {
	IsSuccess bool   `json:"isSuccess"`
	ShareID   string `json:"share_id"`
	IsSend    bool   `json:"isSend"`
	RemainCnt int    `json:"remainCnt"`
}

// MMSContentContract carries an MMS attachment inside NotificationDataContract.
type MMSContentContract struct {
	ContentsString   string `json:"mContentsString,omitempty"`
	ContentsType     string `json:"mContentsType,omitempty"`
	ContentsFileName string `json:"mContentsFileName,omitempty"`
	ContentsHashCode int32  `json:"mContentsHashCode,omitempty"`
}

// NotificationDataContract carries notification posts, removals, replies, and mute toggles.
type NotificationDataContract struct {
	Type                           int                  `json:"type,omitempty"`
	FlowKey                        string               `json:"flowKey,omitempty"`
	Key                            string               `json:"key,omitempty"`
	PackageName                    string               `json:"packageName,omitempty"`
	ApplicationName                string               `json:"applicationName,omitempty"`
	Title                          string               `json:"title,omitempty"`
	Sender                         string               `json:"sender,omitempty"`
	Text                           string               `json:"text,omitempty"`
	PhoneNumber                    string               `json:"phoneNumber,omitempty"`
	Ticks                          int64                `json:"ticks,omitempty"`
	Count                          int                  `json:"count,omitempty"`
	IsReplyEnable                  bool                 `json:"isReplyEnable,omitempty"`
	IsChat                         bool                 `json:"isChat,omitempty"`
	IsReceived                     bool                 `json:"isReceived,omitempty"`
	NotificationColor              int32                `json:"notificationColor,omitempty"`
	Icon                           string               `json:"icon,omitempty"`
	IconHashCode                   int32                `json:"iconHashCode,omitempty"`
	AttachImage                    string               `json:"attachImage,omitempty"`
	AttachImageHashCode            int32                `json:"attachImageHashCode,omitempty"`
	LargeIcon                      string               `json:"largeIcon,omitempty"`
	LargeIconHashCode              int32                `json:"largeIconHashCode,omitempty"`
	SmallIcon                      string               `json:"smallIcon,omitempty"`
	SmallIconHashCode              int32                `json:"smallIconHashCode,omitempty"`
	WearableExtenderBackground     string               `json:"wearableExtenderBackground,omitempty"`
	WearableExtenderBackgroundHash int32                `json:"wearableExtenderBackgroundHashCode,omitempty"`
	MsgID                          string               `json:"msgId,omitempty"`
	Group                          string               `json:"group,omitempty"`
	Tag                            string               `json:"tag,omitempty"`
	IsReplyFailed                  bool                 `json:"isReplyFailed,omitempty"`
	IsMMS                          bool                 `json:"isMMS,omitempty"`
	MMSContents                    []MMSContentContract `json:"MMSContentsData,omitempty"`
	IsSuccessGettingMessage        bool                 `json:"isSuccessGettingMessage,omitempty"`
	HasSound                       bool                 `json:"hasSound,omitempty"`
	HasVibrate                     bool                 `json:"hasVibrate,omitempty"`
	IsAlarmOff                     *bool                `json:"isAlarmOff,omitempty"`
}

// CallDataContract carries phone call state notifications.
type CallDataContract struct {
	VideoCallFlag bool   `json:"bVideoCallFlag"`
	Name          string `json:"sName"`
	Number        string `json:"sNumber"`
	CallState     string `json:"sCallState"`
	NumberType    string `json:"sNumberType"`
	UserIcon      string `json:"sUserIcon,omitempty"`
}

// AlarmDataContract carries phone alarm alerts.
type AlarmDataContract struct {
	Name        string `json:"sName"`
	Time        string `json:"sTime"`
	AlertTime   string `json:"sAlertTime"`
	AlarmStatus string `json:"sAlarmStatus"`
	SnoozeAvail bool   `json:"bSzActive"`
}

// ClipboardSyncDataContract carries clipboard enable/disable toggles and text/image/HTML sync payloads.
type ClipboardSyncDataContract struct {
	IsSync   bool           `json:"isSync"`
	Type     int            `json:"type"`
	ClipData string         `json:"clipData,omitempty"`
	FileList []FileInfoData `json:"fileList,omitempty"`
}

// DragStartDataContract announces cross-device drag-and-drop initiation.
type DragStartDataContract struct {
	FileList  []FileInfoData `json:"fileList,omitempty"`
	Thumbnail string         `json:"thumbnail,omitempty"`
}

// MirroringInfoDataContract carries Smart View control signaling.
type MirroringInfoDataContract struct {
	CmdType     string `json:"cmdType"`
	HostName    string `json:"hostName,omitempty"`
	MainPortNum int    `json:"mainPortNum"`
	Version     int    `json:"version"`
	IVString    string `json:"ivString,omitempty"`
}

// WidiStatusInfoDataContract carries Wi-Fi Direct group owner status updates.
type WidiStatusInfoDataContract struct {
	Status    string `json:"status"`
	GroupName string `json:"groupName,omitempty"`
}
