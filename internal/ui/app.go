//go:build linux

package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/clipboard"
	"github.com/bana-io/samsung-flow-go-linux/internal/ipc"
	"github.com/bana-io/samsung-flow-go-linux/internal/notifications"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/discovery"
	"github.com/bana-io/samsung-flow-go-linux/internal/qt6"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
	"github.com/bana-io/samsung-flow-go-linux/internal/transfer"
)

const AppID = "io.bana.SamsungFlow"

// ClientApp hosts the Qt 6 Widgets user interface backed by samsung-flowd over Unix IPC.
type ClientApp struct {
	socketPath string
	log        *slog.Logger
	app        *qt6.App
	win        *qt6.Window
	toast      *qt6.ToastOverlay
	stack      *qt6.ViewStack

	statusLabel     *qt6.Label
	quickConnBtn    *qt6.Button
	clipToggle      *qt6.ToggleButton
	dndToggle       *qt6.ToggleButton
	updatingToggles bool

	reconnectBanner *qt6.Banner
	callBanner      *qt6.Banner
	alarmBanner     *qt6.Banner

	// Flow tab widgets
	welcomeBox  *qt6.Box
	flowMainBox *qt6.Box
	historyList *qt6.Box
	composerEnt *qt6.Entry

	// Notifications & Thread tab widgets
	notiFilter       string
	notiList         *qt6.Box
	activeThreadTag  string
	activeThreadMeta *store.NotificationRecord
	threadBox        *qt6.Box
	threadHeaderLbl  *qt6.Label
	threadMessages   *qt6.Box
	threadReplyEnt   *qt6.Entry

	// Devices & Pairing tab widgets
	passkeyBox   *qt6.Box
	passkeyTitle *qt6.Label
	passkeyCode  *qt6.Label
	pairedList   *qt6.Box
	scanBtn      *qt6.Button
	scannedList  *qt6.Box

	// Settings tab widgets
	updatingPrefs bool
	connDropDown  *qt6.DropDown
	folderRow     *qt6.ActionRow
	notiDropDown  *qt6.DropDown
	enterSwitch   *qt6.SwitchRow
	themeDropDown *qt6.DropDown
	identityRow   *qt6.ActionRow

	mu           sync.Mutex
	state        ipc.DaemonState
	lastShownErr string
	discovered   []discovery.DiscoveredDevice
	progress     map[string]transfer.ProgressEvent
}

// Run launches the Qt 6 Samsung Flow desktop window connected to socketPath.
func Run(socketPath string) int {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	logger.Info("starting samsung-flow UI", "socket", socketPath)
	ui := &ClientApp{
		socketPath: socketPath,
		log:        logger,
		notiFilter: "all",
		progress:   make(map[string]transfer.ProgressEvent),
	}
	ui.app = qt6.NewApp(AppID)
	ui.app.OnActivate(ui.onActivate)
	return ui.app.Run()
}

func (u *ClientApp) onActivate() {
	qt6.LoadStyleSheet(appQSS)
	u.win = qt6.NewWindow(u.app, "Samsung Flow", 960, 680)

	toolbar := qt6.NewToolbarView()
	header := qt6.NewHeaderBar()

	// Left header controls: Connection status pill + Quick Connect/Disconnect
	leftBox := qt6.NewBox(qt6.Horizontal, 8)
	u.statusLabel = qt6.NewLabel("Disconnected")
	u.statusLabel.AddCSSClass("status-pill-idle")
	leftBox.Append(u.statusLabel.Widget)

	u.quickConnBtn = qt6.NewButton("Connect")
	u.quickConnBtn.OnClicked(func() {
		u.mu.Lock()
		st := u.state.State
		u.mu.Unlock()
		if st == ipc.StateConnected || st == ipc.StateConnecting || st == ipc.StateReconnecting {
			u.asyncCall(ipc.MethodDisconnect, nil, "Disconnected")
		} else {
			u.asyncCall(ipc.MethodConnect, ipc.ConnectParams{}, "")
		}
	})
	leftBox.Append(u.quickConnBtn.Widget)
	header.PackStart(leftBox.Widget)

	// ViewStack & Center ViewSwitcher
	u.stack = qt6.NewViewStack()
	header.SetTitleWidget(qt6.NewViewSwitcher(u.stack))

	// Right header controls: Clipboard Sync & Do Not Disturb toggles
	rightBox := qt6.NewBox(qt6.Horizontal, 6)
	u.clipToggle = qt6.NewIconToggleButton("edit-paste-symbolic")
	u.clipToggle.SetTooltip("Toggle bidirectional Clipboard Sync")
	u.clipToggle.OnToggled(func() {
		if u.updatingToggles {
			return
		}
		enabled := u.clipToggle.Active()
		msg := "Clipboard sync disabled"
		if enabled {
			msg = "Clipboard sync enabled"
		}
		u.asyncCall(ipc.MethodSetClipboardSync, ipc.SetClipboardParams{Enabled: enabled}, msg)
	})
	rightBox.Append(u.clipToggle.Widget)

	u.dndToggle = qt6.NewIconToggleButton("notifications-disabled-symbolic")
	u.dndToggle.SetTooltip("Do Not Disturb (suppress notification banners)")
	u.dndToggle.OnToggled(func() {
		if u.updatingToggles {
			return
		}
		dnd := u.dndToggle.Active()
		u.asyncCall(ipc.MethodUpdateSettings, ipc.UpdateSettingsParams{DoNotDisturb: &dnd}, "")
	})
	rightBox.Append(u.dndToggle.Widget)
	header.PackEnd(rightBox.Widget)
	toolbar.AddTopBar(header.Widget)

	// Top Dynamic Banners
	u.reconnectBanner = qt6.NewBanner("Connection interrupted — attempting to reconnect to your phone...")
	u.reconnectBanner.SetButtonLabel("Stop")
	u.reconnectBanner.OnButtonClicked(func() {
		u.asyncCall(ipc.MethodDisconnect, nil, "Reconnection stopped")
	})
	toolbar.AddTopBar(u.reconnectBanner.Widget)

	u.callBanner = qt6.NewBanner("")
	toolbar.AddTopBar(u.callBanner.Widget)

	u.alarmBanner = qt6.NewBanner("")
	u.alarmBanner.SetButtonLabel("Dismiss Alarm")
	u.alarmBanner.OnButtonClicked(func() {
		u.alarmBanner.SetRevealed(false)
		u.asyncCall(ipc.MethodRespondAlarm, ipc.RespondAlarmParams{Snooze: false}, "Alarm dismissed")
	})
	toolbar.AddTopBar(u.alarmBanner.Widget)

	// Build the 4 main views
	u.stack.AddTitledWithIcon(u.buildFlowTab(), "flow", "Flow", "mail-send-receive-symbolic")
	u.stack.AddTitledWithIcon(u.buildNotificationsTab(), "notifications", "Notifications", "preferences-system-notifications-symbolic")
	u.stack.AddTitledWithIcon(u.buildDevicesTab(), "devices", "Devices", "phone-symbolic")
	u.stack.AddTitledWithIcon(u.buildSettingsTab(), "settings", "Settings", "emblem-system-symbolic")

	toolbar.SetContent(u.stack.Widget)
	u.toast = qt6.NewToastOverlay(toolbar.Widget)

	// Window-wide Drag-and-Drop file/folder sharing!
	u.toast.AttachFileDropTarget(func(paths []string) {
		u.shareLocalFiles(paths)
	})

	// Native Wayland/X11 QClipboard text watcher -> forwards copied text when Clipboard Sync is enabled!
	qt6.WatchClipboardText(func(txt string) {
		u.mu.Lock()
		clipOn := u.state.IsClipboardOn && u.state.State == ipc.StateConnected
		u.mu.Unlock()
		if clipOn && strings.TrimSpace(txt) != "" {
			go func() {
				cli, err := ipc.Dial(u.socketPath)
				if err != nil {
					return
				}
				defer cli.Close()
				_ = cli.Call(context.Background(), ipc.MethodPushClipboard, ipc.PushClipboardParams{Text: txt}, nil)
			}()
		}
	})

	u.win.SetContent(u.toast.Widget)
	u.win.Present()

	go u.startEventStream()
	u.refreshAllAsync()
}

func (u *ClientApp) buildFlowTab() qt6.Widget {
	root := qt6.NewBox(qt6.Vertical, 0)
	root.SetVExpand(true)
	root.SetHExpand(true)

	// Unpaired Welcome Onboarding View (IntroPage equivalent)
	u.welcomeBox = qt6.NewBox(qt6.Vertical, 12)
	u.welcomeBox.SetVExpand(true)
	sp := qt6.NewStatusPage(
		"phone-symbolic",
		"Welcome to Samsung Flow",
		"Experience seamless, secure connectivity across your Samsung Galaxy phone, tablet, and Linux PC.\nOpen Samsung Flow on your phone to pair over Wi-Fi/LAN or Bluetooth.",
	)
	startBtn := qt6.NewButton("Scan & Pair Device")
	startBtn.AddCSSClass("suggested-action")
	startBtn.AddCSSClass("pill")
	startBtn.SetHAlign(qt6.AlignCenter)
	startBtn.OnClicked(func() {
		u.stack.SetVisibleChildName("devices")
		u.triggerDeviceScan()
	})
	sp.SetChild(startBtn.Widget)
	sp.SetVExpand(true)
	u.welcomeBox.Append(sp.Widget)
	root.Append(u.welcomeBox.Widget)

	// Connected / Paired Shared Stream View (FlowHistoryPage equivalent)
	u.flowMainBox = qt6.NewBox(qt6.Vertical, 0)
	u.flowMainBox.SetVExpand(true)
	u.flowMainBox.SetHExpand(true)

	u.historyList = qt6.NewBox(qt6.Vertical, 10)
	u.historyList.SetMargins(16, 16, 16, 16)
	scroll := qt6.NewScrolledWindow(qt6.NewClamp(820, u.historyList.Widget))
	u.flowMainBox.Append(scroll.Widget)
	u.flowMainBox.Append(qt6.NewSeparator())

	// Bottom Composer Bar
	compWrap := qt6.NewBox(qt6.Horizontal, 8)
	compWrap.SetMargins(10, 12, 16, 16)

	attachFileBtn := qt6.NewIconButton("mail-attachment-symbolic")
	attachFileBtn.SetTooltip("Share files to phone")
	attachFileBtn.OnClicked(func() {
		u.win.OpenFilesDialog("Select files to share via Samsung Flow", func(paths []string) {
			u.shareLocalFiles(paths)
		})
	})
	compWrap.Append(attachFileBtn.Widget)

	attachDirBtn := qt6.NewIconButton("folder-open-symbolic")
	attachDirBtn.SetTooltip("Share a folder to phone")
	attachDirBtn.OnClicked(func() {
		u.win.SelectFolderDialog("Select folder to share via Samsung Flow", func(dir string) {
			if dir != "" {
				u.shareLocalFiles([]string{dir})
			}
		})
	})
	compWrap.Append(attachDirBtn.Widget)

	u.composerEnt = qt6.NewEntry("Enter text or URL to share, or drag & drop files anywhere...")
	u.composerEnt.SetHExpand(true)
	u.composerEnt.OnActivate(func() {
		u.mu.Lock()
		enterSend := u.state.Settings.SendWithEnter
		u.mu.Unlock()
		if enterSend {
			u.sendComposerText()
		}
	})
	compWrap.Append(u.composerEnt.Widget)

	sendBtn := qt6.NewButton("Send")
	sendBtn.AddCSSClass("suggested-action")
	sendBtn.OnClicked(u.sendComposerText)
	compWrap.Append(sendBtn.Widget)

	u.flowMainBox.Append(qt6.NewClamp(820, compWrap.Widget))
	root.Append(u.flowMainBox.Widget)
	return root.Widget
}

func (u *ClientApp) buildNotificationsTab() qt6.Widget {
	outer := qt6.NewBox(qt6.Horizontal, 0)
	outer.SetVExpand(true)
	outer.SetHExpand(true)

	// Left / Main Notification Feed
	feedCol := qt6.NewBox(qt6.Vertical, 8)
	feedCol.SetHExpand(true)
	feedCol.SetVExpand(true)

	filterBar := qt6.NewBox(qt6.Horizontal, 6)
	filterBar.SetMargins(12, 4, 16, 16)
	for _, item := range []struct{ key, title string }{
		{"all", "All"},
		{"messages", "Messages"},
		{"calls", "Calls"},
		{"other", "Other Apps"},
	} {
		fKey := item.key
		btn := qt6.NewButton(item.title)
		btn.OnClicked(func() {
			u.notiFilter = fKey
			u.refreshNotificationsAsync()
		})
		filterBar.Append(btn.Widget)
	}
	spacer := qt6.NewBox(qt6.Horizontal, 0)
	spacer.SetHExpand(true)
	filterBar.Append(spacer.Widget)

	clearBtn := qt6.NewButton("Dismiss All")
	clearBtn.OnClicked(func() {
		u.asyncCall(ipc.MethodDismissNoti, ipc.DismissParams{Key: ""}, "Dismissed notifications")
	})
	filterBar.Append(clearBtn.Widget)
	feedCol.Append(filterBar.Widget)

	u.notiList = qt6.NewBox(qt6.Vertical, 8)
	u.notiList.SetMargins(8, 16, 16, 16)
	feedCol.Append(qt6.NewScrolledWindow(qt6.NewClamp(780, u.notiList.Widget)).Widget)
	outer.Append(feedCol.Widget)

	// Right Split Chat Thread Pane (ChatPage equivalent — shown when a conversation is opened)
	u.threadBox = qt6.NewBox(qt6.Vertical, 8)
	u.threadBox.SetSizeRequest(360, -1)
	u.threadBox.SetVExpand(true)
	u.threadBox.SetVisible(false)

	thHeader := qt6.NewBox(qt6.Horizontal, 8)
	thHeader.SetMargins(12, 6, 12, 12)
	u.threadHeaderLbl = qt6.NewLabel("Conversation")
	u.threadHeaderLbl.SetHExpand(true)
	u.threadHeaderLbl.SetXAlign(0)
	thHeader.Append(u.threadHeaderLbl.Widget)

	closeThBtn := qt6.NewIconButton("window-close-symbolic")
	closeThBtn.OnClicked(func() {
		u.activeThreadTag = ""
		u.activeThreadMeta = nil
		u.threadBox.SetVisible(false)
	})
	thHeader.Append(closeThBtn.Widget)
	u.threadBox.Append(thHeader.Widget)
	u.threadBox.Append(qt6.NewSeparator())

	u.threadMessages = qt6.NewBox(qt6.Vertical, 8)
	u.threadMessages.SetMargins(10, 10, 12, 12)
	u.threadBox.Append(qt6.NewScrolledWindow(u.threadMessages.Widget).Widget)
	u.threadBox.Append(qt6.NewSeparator())

	replyBar := qt6.NewBox(qt6.Horizontal, 6)
	replyBar.SetMargins(8, 12, 12, 12)
	u.threadReplyEnt = qt6.NewEntry("Write a reply...")
	u.threadReplyEnt.SetHExpand(true)
	u.threadReplyEnt.OnActivate(u.sendThreadReply)
	replyBar.Append(u.threadReplyEnt.Widget)

	replyBtn := qt6.NewButton("Reply")
	replyBtn.AddCSSClass("suggested-action")
	replyBtn.OnClicked(u.sendThreadReply)
	replyBar.Append(replyBtn.Widget)
	u.threadBox.Append(replyBar.Widget)

	outer.Append(u.threadBox.Widget)
	return outer.Widget
}

func (u *ClientApp) buildDevicesTab() qt6.Widget {
	col := qt6.NewBox(qt6.Vertical, 16)
	col.SetMargins(20, 24, 20, 20)

	// 1. Passkey Confirmation Card (RegistrationPasskeyPage / PairPasskeyPage)
	u.passkeyBox = qt6.NewBox(qt6.Vertical, 12)
	u.passkeyBox.AddCSSClass("passkey-card")
	u.passkeyBox.SetVisible(false)

	u.passkeyTitle = qt6.NewLabel("Confirm passkey on your phone")
	u.passkeyBox.Append(u.passkeyTitle.Widget)

	u.passkeyCode = qt6.NewLabel("------")
	u.passkeyCode.AddCSSClass("passkey-digits")
	u.passkeyBox.Append(u.passkeyCode.Widget)

	pkActions := qt6.NewBox(qt6.Horizontal, 12)
	pkActions.SetHAlign(qt6.AlignCenter)
	confirmBtn := qt6.NewButton("Confirm Passkey")
	confirmBtn.AddCSSClass("suggested-action")
	confirmBtn.OnClicked(func() {
		u.passkeyBox.SetVisible(false)
		u.asyncCall(ipc.MethodConfirmPIN, ipc.ConfirmPINParams{Accept: true}, "Passkey confirmed — waiting for phone...")
	})
	cancelBtn := qt6.NewButton("Cancel")
	cancelBtn.AddCSSClass("destructive-action")
	cancelBtn.OnClicked(func() {
		u.passkeyBox.SetVisible(false)
		u.asyncCall(ipc.MethodConfirmPIN, ipc.ConfirmPINParams{Accept: false}, "Pairing canceled")
	})
	pkActions.Append(confirmBtn.Widget)
	pkActions.Append(cancelBtn.Widget)
	u.passkeyBox.Append(pkActions.Widget)
	col.Append(u.passkeyBox.Widget)

	// 2. Enrolled / Paired Devices Section (ManageDevicesPage)
	pairedHdr := qt6.NewLabel("Registered Devices")
	pairedHdr.AddCSSClass("title-3")
	pairedHdr.SetXAlign(0)
	col.Append(pairedHdr.Widget)

	u.pairedList = qt6.NewBox(qt6.Vertical, 8)
	col.Append(u.pairedList.Widget)

	// 3. Nearby Device Scanner Section (PairPage)
	scanHdrRow := qt6.NewBox(qt6.Horizontal, 10)
	scanHdr := qt6.NewLabel("Available Nearby Devices (Wi-Fi / LAN & Bluetooth)")
	scanHdr.AddCSSClass("title-3")
	scanHdr.SetHExpand(true)
	scanHdr.SetXAlign(0)
	scanHdrRow.Append(scanHdr.Widget)

	u.scanBtn = qt6.NewButton("Scan for Devices")
	u.scanBtn.AddCSSClass("suggested-action")
	u.scanBtn.OnClicked(u.triggerDeviceScan)
	scanHdrRow.Append(u.scanBtn.Widget)
	col.Append(scanHdrRow.Widget)

	u.scannedList = qt6.NewBox(qt6.Vertical, 8)
	hint := qt6.NewLabel("Open the Samsung Flow app on your phone or tablet, then click \"Scan for Devices\".")
	hint.AddCSSClass("meta-caption")
	hint.SetXAlign(0)
	u.scannedList.Append(hint.Widget)
	col.Append(u.scannedList.Widget)

	return qt6.NewScrolledWindow(qt6.NewClamp(760, col.Widget)).Widget
}

func (u *ClientApp) buildSettingsTab() qt6.Widget {
	page := qt6.NewPreferencesPage()

	// Group 1: Connection & File Transfers
	connGrp := qt6.NewPreferencesGroup("Connection & Transfers", "Configure how Samsung Flow connects and stores received files")

	connRow := qt6.NewActionRow("Preferred Connection Method", "Used when connecting to registered devices")
	u.connDropDown = qt6.NewDropDown([]string{"Wi-Fi or LAN", "Bluetooth"})
	u.connDropDown.SetVAlign(qt6.AlignCenter)
	u.connDropDown.OnChanged(func() {
		if u.updatingPrefs {
			return
		}
		ct := store.ConnectionWiFi
		if u.connDropDown.Selected() == 1 {
			ct = store.ConnectionBluetooth
		}
		u.asyncCall(ipc.MethodUpdateSettings, ipc.UpdateSettingsParams{ConnectionType: &ct}, "Updated connection method")
	})
	connRow.AddSuffix(u.connDropDown.Widget)
	connGrp.Add(connRow.Widget)

	u.folderRow = qt6.NewActionRow("Downloads Folder", store.DefaultIncomingFolder())
	pickFolderBtn := qt6.NewButton("Change...")
	pickFolderBtn.SetVAlign(qt6.AlignCenter)
	pickFolderBtn.OnClicked(func() {
		u.win.SelectFolderDialog("Choose Samsung Flow Downloads Folder", func(folder string) {
			if folder != "" {
				u.asyncCall(ipc.MethodUpdateSettings, ipc.UpdateSettingsParams{IncomingFolder: &folder}, "Updated downloads folder")
			}
		})
	})
	openFolderBtn := qt6.NewIconButton("folder-open-symbolic")
	openFolderBtn.SetVAlign(qt6.AlignCenter)
	openFolderBtn.SetTooltip("Open Downloads folder")
	openFolderBtn.OnClicked(func() {
		u.mu.Lock()
		dir := u.state.Settings.IncomingFolder
		u.mu.Unlock()
		if dir != "" {
			_ = os.MkdirAll(dir, 0o755)
			openWithXDG(dir)
		}
	})
	u.folderRow.AddSuffix(pickFolderBtn.Widget)
	u.folderRow.AddSuffix(openFolderBtn.Widget)
	connGrp.Add(u.folderRow.Widget)
	page.AddGroup(connGrp)

	// Group 2: Notifications & Messaging
	notiGrp := qt6.NewPreferencesGroup("Notifications & Messaging", "Control desktop banners and composer keyboard shortcuts")

	notiRow := qt6.NewActionRow("Show Phone Notifications", "Choose where incoming phone notifications appear")
	u.notiDropDown = qt6.NewDropDown([]string{"Banner and Notification Center", "Banner Only", "Notification Center Only"})
	u.notiDropDown.SetVAlign(qt6.AlignCenter)
	u.notiDropDown.OnChanged(func() {
		if u.updatingPrefs {
			return
		}
		mode := store.ShowNotificationMode(u.notiDropDown.Selected())
		u.asyncCall(ipc.MethodUpdateSettings, ipc.UpdateSettingsParams{ShowNotifications: &mode}, "")
	})
	notiRow.AddSuffix(u.notiDropDown.Widget)
	notiGrp.Add(notiRow.Widget)

	u.enterSwitch = qt6.NewSwitchRow("Send Messages with Enter Key", "Press Enter in the composer to send immediately")
	u.enterSwitch.OnChanged(func() {
		if u.updatingPrefs {
			return
		}
		v := u.enterSwitch.Active()
		u.asyncCall(ipc.MethodUpdateSettings, ipc.UpdateSettingsParams{SendWithEnter: &v}, "")
	})
	notiGrp.Add(u.enterSwitch.Widget)
	page.AddGroup(notiGrp)

	// Group 3: Appearance
	appGrp := qt6.NewPreferencesGroup("Appearance", "")
	themeRow := qt6.NewActionRow("Color Theme", "Switch between System, Dark, and Light OneUI-inspired themes")
	u.themeDropDown = qt6.NewDropDown([]string{"Follow System", "Dark", "Light"})
	u.themeDropDown.SetVAlign(qt6.AlignCenter)
	u.themeDropDown.OnChanged(func() {
		if u.updatingPrefs {
			return
		}
		dm := store.DisplayMode(u.themeDropDown.Selected())
		applyDisplayMode(dm)
		u.asyncCall(ipc.MethodUpdateSettings, ipc.UpdateSettingsParams{DisplayMode: &dm}, "")
	})
	themeRow.AddSuffix(u.themeDropDown.Widget)
	appGrp.Add(themeRow.Widget)
	page.AddGroup(appGrp)

	// Group 4: About & Protocol Compatibility
	qtVer := qt6.Version()
	aboutGrp := qt6.NewPreferencesGroup("About Samsung Flow for Linux", "Clean-room Go + Qt 6 Widgets port compatible with Samsung Flow 4.9.1902.0")
	u.identityRow = qt6.NewActionRow("This Linux PC", "Loading local identity...")
	aboutGrp.Add(u.identityRow.Widget)
	verRow := qt6.NewActionRow(
		"Runtime & Protocol Versions",
		fmt.Sprintf("Qt %s • Auth Protocol v15 (SecureSecretUsage) • Notification Protocol v14 (AES-128-CBC / Dynamic-IV CTR)", qtVer),
	)
	aboutGrp.Add(verRow.Widget)
	licRow := qt6.NewActionRow("License", "GNU General Public License v3.0 (GPL-3.0)")
	aboutGrp.Add(licRow.Widget)
	page.AddGroup(aboutGrp)

	return page.Widget
}

func applyDisplayMode(dm store.DisplayMode) {
	switch dm {
	case store.DisplayModeDark:
		qt6.SetColorScheme(qt6.ColorSchemeForceDark)
	case store.DisplayModeLight:
		qt6.SetColorScheme(qt6.ColorSchemeForceLight)
	default:
		qt6.SetColorScheme(qt6.ColorSchemeDefault)
	}
}

func (u *ClientApp) startEventStream() {
	for {
		u.log.Info("subscribing to samsung-flowd event stream", "socket", u.socketPath)
		err := ipc.Subscribe(context.Background(), u.socketPath, func(ev ipc.Event) {
			switch ev.Event {
			case ipc.EventStateChanged:
				var st ipc.DaemonState
				if json.Unmarshal(ev.Payload, &st) == nil {
					qt6.IdleAdd(func() { u.applyState(st) })
				}
			case ipc.EventPINRequired:
				var p ipc.PINPromptPayload
				if json.Unmarshal(ev.Payload, &p) == nil {
					u.log.Info("PIN confirmation requested", "deviceName", p.DeviceName, "pin", p.PIN)
					qt6.IdleAdd(func() {
						u.passkeyTitle.SetText(fmt.Sprintf("Confirm passkey on %s", p.DeviceName))
						u.passkeyCode.SetText(p.PIN)
						u.passkeyBox.SetVisible(true)
						u.stack.SetVisibleChildName("devices")
					})
				}
			case ipc.EventHistoryUpdated:
				u.refreshHistoryAsync()
			case ipc.EventTransferProgress:
				var pr transfer.ProgressEvent
				if json.Unmarshal(ev.Payload, &pr) == nil {
					u.mu.Lock()
					u.progress[pr.ShareID] = pr
					u.mu.Unlock()
					u.refreshHistoryAsync()
				}
			case ipc.EventNotificationsUpdated:
				u.refreshNotificationsAsync()
				if u.activeThreadTag != "" {
					u.refreshThreadAsync(u.activeThreadTag)
				}
			case ipc.EventCall:
				var ce notifications.CallEvent
				if json.Unmarshal(ev.Payload, &ce) == nil {
					qt6.IdleAdd(func() {
						if ce.IsRinging {
							u.callBanner.SetTitle(fmt.Sprintf("Incoming call on phone: %s (%s)", ce.Name, ce.Number))
							u.callBanner.SetRevealed(true)
						} else {
							u.callBanner.SetRevealed(false)
						}
					})
				}
			case ipc.EventAlarm:
				var ae notifications.AlarmEvent
				if json.Unmarshal(ev.Payload, &ae) == nil {
					qt6.IdleAdd(func() {
						if ae.IsAlerting {
							u.alarmBanner.SetTitle(fmt.Sprintf("Phone Alarm (%s): %s", ae.Time, ae.Name))
							u.alarmBanner.SetRevealed(true)
						} else {
							u.alarmBanner.SetRevealed(false)
						}
					})
				}
			case ipc.EventClipboard:
				var ce clipboard.Event
				if json.Unmarshal(ev.Payload, &ce) == nil && ce.Direction == "incoming" {
					qt6.IdleAdd(func() {
						if ce.Text != "" {
							qt6.SetClipboardText(ce.Text)
						} else if ce.ImagePath != "" {
							if raw, err := os.ReadFile(ce.ImagePath); err == nil {
								qt6.SetClipboardPNG(raw)
							}
						}
						if !u.state.Settings.BlockClipboardToast {
							u.toast.ShowToast("Clipboard synced from phone")
						}
					})
				}
			}
		})
		if err != nil {
			u.log.Warn("event stream disconnected, retrying", "err", err)
		}
		time.Sleep(1 * time.Second)
	}
}

func (u *ClientApp) refreshAllAsync() {
	go func() {
		cli, err := ipc.Dial(u.socketPath)
		if err != nil {
			qt6.IdleAdd(func() {
				u.toast.ShowToast("Cannot reach samsung-flowd: " + err.Error())
			})
			return
		}
		defer cli.Close()

		var st ipc.DaemonState
		if cli.Call(context.Background(), ipc.MethodStatus, nil, &st) == nil {
			qt6.IdleAdd(func() { u.applyState(st) })
		}
	}()
	u.refreshHistoryAsync()
	u.refreshNotificationsAsync()
}

func (u *ClientApp) applyState(st ipc.DaemonState) {
	u.mu.Lock()
	prevState := u.state.State
	prevErr := u.lastShownErr
	u.state = st
	if st.LastError == "" {
		u.lastShownErr = ""
	}
	u.mu.Unlock()

	if prevState != st.State || (st.LastError != "" && st.LastError != prevErr) {
		devName := ""
		if st.ActiveDevice != nil {
			devName = st.ActiveDevice.DisplayName()
		}
		if st.LastError != "" && st.LastError != prevErr {
			u.log.Error("daemon state updated with error", "state", st.State, "device", devName, "transport", st.Transport, "err", st.LastError)
			u.mu.Lock()
			u.lastShownErr = st.LastError
			u.mu.Unlock()
			u.toast.ShowToast(st.LastError)
		} else {
			u.log.Info("connection state changed", "from", prevState, "to", st.State, "device", devName, "transport", st.Transport)
		}
	}

	hasPaired := len(st.Settings.PairedDevices) > 0
	u.welcomeBox.SetVisible(!hasPaired && st.State != ipc.StateConnected)
	u.flowMainBox.SetVisible(hasPaired || st.State == ipc.StateConnected)

	switch st.State {
	case ipc.StateConnected:
		devName := "Phone"
		if st.ActiveDevice != nil {
			devName = st.ActiveDevice.DisplayName()
		}
		u.statusLabel.SetText(fmt.Sprintf("Connected • %s (%s)", devName, strings.ToUpper(st.Transport)))
		u.statusLabel.RemoveCSSClass("status-pill-idle")
		u.statusLabel.AddCSSClass("status-pill-connected")
		u.quickConnBtn.SetLabel("Disconnect")
		u.quickConnBtn.SetSensitive(true)
	case ipc.StateConnecting:
		u.statusLabel.SetText("Connecting...")
		u.quickConnBtn.SetLabel("Cancel")
		u.quickConnBtn.SetSensitive(true)
	case ipc.StatePairing:
		u.statusLabel.SetText("Pairing...")
		u.quickConnBtn.SetSensitive(false)
	case ipc.StateReconnecting:
		u.statusLabel.SetText("Reconnecting...")
		u.quickConnBtn.SetLabel("Stop")
		u.quickConnBtn.SetSensitive(true)
	case ipc.StateScanning:
		u.statusLabel.SetText("Scanning...")
	default:
		u.statusLabel.SetText("Disconnected")
		u.statusLabel.RemoveCSSClass("status-pill-connected")
		u.statusLabel.AddCSSClass("status-pill-idle")
		u.quickConnBtn.SetLabel("Connect")
		u.quickConnBtn.SetSensitive(hasPaired)
	}

	u.reconnectBanner.SetRevealed(st.State == ipc.StateReconnecting)
	if st.PendingPIN != "" {
		u.passkeyTitle.SetText(fmt.Sprintf("Confirm passkey on %s", st.PendingPeerName))
		u.passkeyCode.SetText(st.PendingPIN)
		u.passkeyBox.SetVisible(true)
	} else if st.State != ipc.StatePairing {
		u.passkeyBox.SetVisible(false)
	}

	u.updatingToggles = true
	u.clipToggle.SetActive(st.IsClipboardOn)
	u.clipToggle.SetSensitive(st.State == ipc.StateConnected)
	u.dndToggle.SetActive(st.IsDoNotDisturb)
	u.updatingToggles = false

	// Update Settings widgets without feedback loops
	u.updatingPrefs = true
	if st.Settings.ConnectionType == store.ConnectionBluetooth {
		u.connDropDown.SetSelected(1)
	} else {
		u.connDropDown.SetSelected(0)
	}
	u.folderRow.SetSubtitle(st.Settings.IncomingFolder)
	u.notiDropDown.SetSelected(int(st.Settings.ShowNotifications))
	u.enterSwitch.SetActive(st.Settings.SendWithEnter)
	u.themeDropDown.SetSelected(int(st.Settings.DisplayMode))
	applyDisplayMode(st.Settings.DisplayMode)
	u.identityRow.SetSubtitle(fmt.Sprintf("%s  •  ID: %s  •  BT: %s", st.Local.DeviceName, st.Local.DeviceID, st.Local.BluetoothMAC))
	u.updatingPrefs = false

	u.renderPairedDevices(st)
}

func (u *ClientApp) renderPairedDevices(st ipc.DaemonState) {
	u.pairedList.Clear()
	if len(st.Settings.PairedDevices) == 0 {
		empty := qt6.NewLabel("No devices registered yet.")
		empty.AddCSSClass("meta-caption")
		empty.SetXAlign(0)
		u.pairedList.Append(empty.Widget)
		return
	}

	for _, dev := range st.Settings.PairedDevices {
		d := dev
		card := qt6.NewBox(qt6.Vertical, 6)
		card.AddCSSClass("noti-card")

		top := qt6.NewBox(qt6.Horizontal, 8)
		isConnected := st.State == ipc.StateConnected && st.ActiveDevice != nil && strings.EqualFold(st.ActiveDevice.DeviceID, d.DeviceID)
		statusBadge := "Disconnected"
		if isConnected {
			statusBadge = "Connected"
		}
		nameLbl := qt6.NewLabel(fmt.Sprintf("%s  (%s • %s)", d.DisplayName(), d.DeviceID, statusBadge))
		nameLbl.SetHExpand(true)
		nameLbl.SetXAlign(0)
		top.Append(nameLbl.Widget)

		if isConnected {
			discBtn := qt6.NewButton("Disconnect")
			discBtn.OnClicked(func() {
				u.asyncCall(ipc.MethodDisconnect, nil, "Disconnected")
			})
			top.Append(discBtn.Widget)
		} else {
			connBtn := qt6.NewButton("Connect")
			connBtn.AddCSSClass("suggested-action")
			connBtn.OnClicked(func() {
				u.asyncCall(ipc.MethodConnect, ipc.ConnectParams{DeviceID: d.DeviceID}, "Connected to "+d.DisplayName())
			})
			top.Append(connBtn.Widget)
		}

		unpairBtn := qt6.NewButton("Deregister")
		unpairBtn.AddCSSClass("destructive-action")
		unpairBtn.OnClicked(func() {
			u.asyncCall(ipc.MethodDeregisterDevice, ipc.DeviceIDParams{DeviceID: d.DeviceID}, "Deregistered "+d.DisplayName())
		})
		top.Append(unpairBtn.Widget)
		card.Append(top.Widget)

		// Inline Rename row
		renRow := qt6.NewBox(qt6.Horizontal, 6)
		renEnt := qt6.NewEntry("Rename device...")
		renEnt.SetText(d.DisplayName())
		renEnt.SetHExpand(true)
		renBtn := qt6.NewButton("Rename")
		renBtn.OnClicked(func() {
			newName := strings.TrimSpace(renEnt.Text())
			if newName != "" {
				u.asyncCall(ipc.MethodRenameDevice, ipc.RenameDeviceParams{DeviceID: d.DeviceID, Name: newName}, "Renamed device")
			}
		})
		renRow.Append(renEnt.Widget)
		renRow.Append(renBtn.Widget)
		card.Append(renRow.Widget)

		u.pairedList.Append(card.Widget)
	}
}

func (u *ClientApp) triggerDeviceScan() {
	u.scanBtn.SetSensitive(false)
	u.scanBtn.SetLabel("Scanning...")
	go func() {
		cli, err := ipc.Dial(u.socketPath)
		if err != nil {
			qt6.IdleAdd(func() {
				u.scanBtn.SetSensitive(true)
				u.scanBtn.SetLabel("Scan for Devices")
				u.toast.ShowToast(err.Error())
			})
			return
		}
		defer cli.Close()

		var res ipc.ScanResult
		u.log.Info("starting device scan")
		err = cli.Call(context.Background(), ipc.MethodScan, ipc.ScanParams{DurationMs: 3500}, &res)
		qt6.IdleAdd(func() {
			u.scanBtn.SetSensitive(true)
			u.scanBtn.SetLabel("Scan for Devices")
			if err != nil {
				u.log.Error("device scan failed", "err", err)
				u.toast.ShowToast("Scan failed: " + err.Error())
				return
			}
			u.log.Info("device scan finished", "count", len(res.Devices))
			for _, d := range res.Devices {
				u.log.Info("discovered device", "name", d.DeviceName, "deviceId", d.DeviceID, "address", d.Address, "authPort", d.AuthPort, "notiPort", d.NotiPort, "transport", d.Transport)
			}
			u.renderDiscoveredDevices(res.Devices)
		})
	}()
}

func (u *ClientApp) renderDiscoveredDevices(devs []discovery.DiscoveredDevice) {
	u.scannedList.Clear()
	if len(devs) == 0 {
		empty := qt6.NewLabel("No nearby Samsung Flow devices responded. Make sure Samsung Flow is open on your phone and on the same Wi-Fi/LAN or paired via Bluetooth.")
		empty.SetWrap(true)
		empty.AddCSSClass("meta-caption")
		empty.SetXAlign(0)
		u.scannedList.Append(empty.Widget)
		return
	}
	for _, d := range devs {
		dev := d
		row := qt6.NewBox(qt6.Horizontal, 10)
		row.AddCSSClass("noti-card")
		icon := "network-wireless-symbolic"
		if dev.Transport == "bluetooth" {
			icon = "bluetooth-active-symbolic"
		}
		row.Append(qt6.NewImageFromIcon(icon, 24))

		lbl := qt6.NewLabel(fmt.Sprintf("%s  •  %s (%s)", dev.DeviceName, dev.Address, strings.ToUpper(dev.Transport)))
		lbl.SetHExpand(true)
		lbl.SetXAlign(0)
		row.Append(lbl.Widget)

		pairBtn := qt6.NewButton("Pair")
		pairBtn.AddCSSClass("suggested-action")
		pairBtn.OnClicked(func() {
			u.log.Info("pair clicked", "deviceName", dev.DeviceName, "deviceId", dev.DeviceID, "address", dev.Address, "authPort", dev.AuthPort, "transport", dev.Transport)
			u.asyncCall(ipc.MethodPair, ipc.PairParams{Device: dev}, "Starting pairing with "+dev.DeviceName+"...")
		})
		row.Append(pairBtn.Widget)
		u.scannedList.Append(row.Widget)
	}
}

func (u *ClientApp) refreshHistoryAsync() {
	go func() {
		cli, err := ipc.Dial(u.socketPath)
		if err != nil {
			return
		}
		defer cli.Close()
		var items []store.NotificationRecord
		if cli.Call(context.Background(), ipc.MethodListHistory, ipc.ListParams{Limit: 150}, &items) == nil {
			qt6.IdleAdd(func() { u.renderFlowHistory(items) })
		}
	}()
}

func (u *ClientApp) renderFlowHistory(items []store.NotificationRecord) {
	u.historyList.Clear()
	if len(items) == 0 {
		empty := qt6.NewLabel("Share text, links, files, or folders — your Flow History will appear here.")
		empty.AddCSSClass("meta-caption")
		empty.SetMargins(32, 32, 0, 0)
		u.historyList.Append(empty.Widget)
		return
	}

	for _, item := range items {
		rec := item
		bubble := qt6.NewBox(qt6.Vertical, 6)
		if rec.IsMine {
			bubble.AddCSSClass("flow-bubble-mine")
			bubble.SetMargins(0, 0, 72, 0)
		} else {
			bubble.AddCSSClass("flow-bubble-peer")
			bubble.SetMargins(0, 0, 0, 72)
		}

		who := "Phone"
		if rec.IsMine {
			who = "This PC"
		}
		ts := time.UnixMilli(rec.Ticks).Format("15:04")
		meta := qt6.NewLabel(fmt.Sprintf("%s • %s", who, ts))
		meta.AddCSSClass("meta-caption")
		meta.SetXAlign(0)
		bubble.Append(meta.Widget)

		switch rec.Category {
		case store.CategoryFile:
			titleLbl := qt6.NewLabel("📎 " + firstText(rec.Title, filepath.Base(rec.LocalFilePath), "Shared File"))
			titleLbl.SetWrap(true)
			titleLbl.SetXAlign(0)
			bubble.Append(titleLbl.Widget)

			// Show progress bar if transferring
			if rec.FileTransferStatus == store.FileStatusSending || rec.FileTransferStatus == store.FileStatusReceiving ||
				rec.FileTransferStatus == store.FileStatusWaitingToSend || rec.FileTransferStatus == store.FileStatusWaitingToReceive {
				pb := qt6.NewProgressBar()
				frac := 0.0
				if rec.FileSize > 0 {
					frac = float64(rec.CompletedFileSize) / float64(rec.FileSize)
				}
				pb.SetFraction(frac)
				bubble.Append(pb.Widget)
			}

			statusLbl := qt6.NewLabel(formatTransferStatus(rec))
			statusLbl.AddCSSClass("meta-caption")
			statusLbl.SetXAlign(0)
			bubble.Append(statusLbl.Widget)

		default:
			bodyLbl := qt6.NewLabel(rec.Content)
			bodyLbl.SetWrap(true)
			bodyLbl.SetSelectable(true)
			bodyLbl.SetXAlign(0)
			bubble.Append(bodyLbl.Widget)

			if rec.OGTitle != "" {
				ogLbl := qt6.NewLabel("🔗 " + rec.OGTitle)
				ogLbl.AddCSSClass("meta-caption")
				ogLbl.SetWrap(true)
				ogLbl.SetXAlign(0)
				bubble.Append(ogLbl.Widget)
			}
		}

		// Bubble action buttons
		actions := qt6.NewBox(qt6.Horizontal, 6)
		if rec.URL != "" {
			openURLBtn := qt6.NewButton("Open Link")
			openURLBtn.OnClicked(func() { openWithXDG(rec.URL) })
			actions.Append(openURLBtn.Widget)
		}
		if rec.Category != store.CategoryFile && rec.Content != "" {
			copyBtn := qt6.NewButton("Copy")
			copyBtn.OnClicked(func() {
				qt6.SetClipboardText(rec.Content)
				u.toast.ShowToast("Copied to clipboard")
			})
			actions.Append(copyBtn.Widget)
		}
		if rec.LocalFilePath != "" {
			openFileBtn := qt6.NewButton("Open")
			openFileBtn.OnClicked(func() { openWithXDG(rec.LocalFilePath) })
			actions.Append(openFileBtn.Widget)

			openDirBtn := qt6.NewButton("Open Folder")
			openDirBtn.OnClicked(func() { openWithXDG(filepath.Dir(rec.LocalFilePath)) })
			actions.Append(openDirBtn.Widget)
		}
		if rec.FileTransferStatus == store.FileStatusSending || rec.FileTransferStatus == store.FileStatusReceiving ||
			rec.FileTransferStatus == store.FileStatusWaitingToSend || rec.FileTransferStatus == store.FileStatusWaitingToReceive {
			cancelBtn := qt6.NewButton("Cancel")
			cancelBtn.OnClicked(func() {
				u.asyncCall(ipc.MethodCancelTransfer, ipc.CancelTransferParams{TargetID: rec.ShareID}, "Transfer canceled")
			})
			actions.Append(cancelBtn.Widget)
		}
		delBtn := qt6.NewIconButton("user-trash-symbolic")
		delBtn.SetTooltip("Delete from history")
		delBtn.OnClicked(func() {
			u.asyncCall(ipc.MethodDeleteRecords, ipc.DeleteRecordsParams{UniqueIDs: []string{rec.UniqueID}}, "")
		})
		actions.Append(delBtn.Widget)
		bubble.Append(actions.Widget)

		u.historyList.Append(bubble.Widget)
	}
}

func (u *ClientApp) refreshNotificationsAsync() {
	filter := u.notiFilter
	go func() {
		cli, err := ipc.Dial(u.socketPath)
		if err != nil {
			return
		}
		defer cli.Close()
		var items []store.NotificationRecord
		if cli.Call(context.Background(), ipc.MethodListNotifications, ipc.ListParams{Filter: filter, Limit: 150}, &items) == nil {
			qt6.IdleAdd(func() { u.renderNotifications(items) })
		}
	}()
}

func (u *ClientApp) renderNotifications(items []store.NotificationRecord) {
	u.notiList.Clear()
	if len(items) == 0 {
		empty := qt6.NewLabel("No phone notifications in this category.")
		empty.AddCSSClass("meta-caption")
		empty.SetMargins(28, 28, 0, 0)
		u.notiList.Append(empty.Widget)
		return
	}

	for _, item := range items {
		rec := item
		card := qt6.NewBox(qt6.Horizontal, 12)
		card.AddCSSClass("noti-card")

		avatarPath := firstText(rec.ProfileImagePath, rec.IconPath)
		if avatarPath != "" {
			card.Append(qt6.NewImageFromFile(avatarPath, 36))
		} else {
			card.Append(qt6.NewImageFromIcon("preferences-system-notifications-symbolic", 28))
		}

		textCol := qt6.NewBox(qt6.Vertical, 4)
		textCol.SetHExpand(true)
		ts := time.UnixMilli(rec.Ticks).Format("15:04")
		hdr := qt6.NewLabel(fmt.Sprintf("%s  •  %s  •  %s", firstText(rec.AppDisplayName, rec.PackageName), rec.Title, ts))
		hdr.SetXAlign(0)
		hdr.SetWrap(true)
		textCol.Append(hdr.Widget)

		body := qt6.NewLabel(rec.Content)
		body.SetXAlign(0)
		body.SetWrap(true)
		body.AddCSSClass("meta-caption")
		textCol.Append(body.Widget)
		card.Append(textCol.Widget)

		btnCol := qt6.NewBox(qt6.Horizontal, 6)
		btnCol.SetVAlign(qt6.AlignCenter)

		if rec.IsChat || rec.IsReplyEnable {
			replyBtn := qt6.NewButton("Reply")
			replyBtn.OnClicked(func() {
				rCopy := rec
				u.activeThreadTag = rCopy.Tag
				u.activeThreadMeta = &rCopy
				u.threadHeaderLbl.SetText(fmt.Sprintf("%s — %s", firstText(rCopy.AppDisplayName, rCopy.PackageName), rCopy.Title))
				u.threadBox.SetVisible(true)
				u.refreshThreadAsync(rCopy.Tag)
			})
			btnCol.Append(replyBtn.Widget)
		}
		if rec.NotificationAlarmSup {
			muteLbl := "Mute App"
			if rec.IsAlarmOff {
				muteLbl = "Unmute App"
			}
			muteBtn := qt6.NewButton(muteLbl)
			muteBtn.OnClicked(func() {
				u.asyncCall(ipc.MethodSetAppMute, ipc.MuteAppParams{
					Tag:         rec.Tag,
					PackageName: rec.PackageName,
					Mute:        !rec.IsAlarmOff,
				}, "Updated app notification mute")
			})
			btnCol.Append(muteBtn.Widget)
		}
		if rec.Key != "" {
			dismissBtn := qt6.NewIconButton("window-close-symbolic")
			dismissBtn.SetTooltip("Dismiss notification on phone")
			dismissBtn.OnClicked(func() {
				u.asyncCall(ipc.MethodDismissNoti, ipc.DismissParams{Key: rec.Key}, "")
			})
			btnCol.Append(dismissBtn.Widget)
		}
		card.Append(btnCol.Widget)
		u.notiList.Append(card.Widget)
	}
}

func (u *ClientApp) refreshThreadAsync(tag string) {
	go func() {
		cli, err := ipc.Dial(u.socketPath)
		if err != nil {
			return
		}
		defer cli.Close()
		var msgs []store.NotificationRecord
		if cli.Call(context.Background(), ipc.MethodListThread, ipc.ThreadParams{Tag: tag}, &msgs) == nil {
			qt6.IdleAdd(func() { u.renderThread(msgs) })
		}
	}()
}

func (u *ClientApp) renderThread(msgs []store.NotificationRecord) {
	u.threadMessages.Clear()
	for _, m := range msgs {
		rec := m
		b := qt6.NewBox(qt6.Vertical, 4)
		if rec.IsMine {
			b.AddCSSClass("flow-bubble-mine")
			b.SetMargins(0, 0, 28, 0)
		} else {
			b.AddCSSClass("flow-bubble-peer")
			b.SetMargins(0, 0, 0, 28)
		}
		txt := qt6.NewLabel(rec.Content)
		txt.SetWrap(true)
		txt.SetSelectable(true)
		txt.SetXAlign(0)
		b.Append(txt.Widget)

		status := time.UnixMilli(rec.Ticks).Format("15:04")
		if rec.IsReplyFailed {
			status += " • Failed to send"
		}
		sub := qt6.NewLabel(status)
		sub.AddCSSClass("meta-caption")
		sub.SetXAlign(0)
		b.Append(sub.Widget)

		if rec.IsReplyFailed {
			retryBtn := qt6.NewButton("Resend")
			retryBtn.OnClicked(func() {
				u.asyncCall(ipc.MethodReply, ipc.ReplyParams{
					Tag:         rec.Tag,
					Group:       rec.GroupName,
					PackageName: rec.PackageName,
					AppName:     rec.AppDisplayName,
					Text:        rec.Content,
				}, "Reply resent")
			})
			b.Append(retryBtn.Widget)
		}
		u.threadMessages.Append(b.Widget)
	}
}

func (u *ClientApp) sendComposerText() {
	txt := strings.TrimSpace(u.composerEnt.Text())
	if txt == "" {
		return
	}
	u.composerEnt.SetText("")
	u.asyncCall(ipc.MethodSendText, ipc.SendTextParams{Text: txt}, "")
}

func (u *ClientApp) shareLocalFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	u.stack.SetVisibleChildName("flow")
	u.asyncCall(ipc.MethodSendFiles, ipc.SendFilesParams{Paths: paths}, fmt.Sprintf("Sharing %d item(s)...", len(paths)))
}

func (u *ClientApp) sendThreadReply() {
	if u.activeThreadMeta == nil {
		return
	}
	txt := strings.TrimSpace(u.threadReplyEnt.Text())
	if txt == "" {
		return
	}
	u.threadReplyEnt.SetText("")
	meta := *u.activeThreadMeta
	u.asyncCall(ipc.MethodReply, ipc.ReplyParams{
		Tag:         meta.Tag,
		Group:       meta.GroupName,
		PackageName: meta.PackageName,
		AppName:     meta.AppDisplayName,
		Text:        txt,
	}, "")
}

func (u *ClientApp) asyncCall(method string, params any, successToast string) {
	go func() {
		cli, err := ipc.Dial(u.socketPath)
		if err != nil {
			qt6.IdleAdd(func() { u.toast.ShowToast("IPC error: " + err.Error()) })
			return
		}
		defer cli.Close()

		err = cli.Call(context.Background(), method, params, nil)
		qt6.IdleAdd(func() {
			if err != nil {
				u.log.Error("IPC call failed", "method", method, "err", err)
				u.toast.ShowToast(err.Error())
				return
			}
			if successToast != "" {
				u.toast.ShowToast(successToast)
			}
		})
	}()
}

func formatTransferStatus(rec store.NotificationRecord) string {
	sizeStr := humanBytes(rec.FileSize)
	switch rec.FileTransferStatus {
	case store.FileStatusWaitingToSend, store.FileStatusSending:
		return fmt.Sprintf("Sending • %s / %s", humanBytes(rec.CompletedFileSize), sizeStr)
	case store.FileStatusWaitingToReceive, store.FileStatusReceiving:
		return fmt.Sprintf("Receiving • %s / %s", humanBytes(rec.CompletedFileSize), sizeStr)
	case store.FileStatusSendCompleted:
		return fmt.Sprintf("Sent • %s", sizeStr)
	case store.FileStatusReceiveCompleted:
		return fmt.Sprintf("Received • %s", sizeStr)
	case store.FileStatusSendCanceled, store.FileStatusReceiveCanceled:
		return "Canceled"
	case store.FileStatusSendFailed, store.FileStatusReceiveFailed:
		return "Transfer failed"
	default:
		return sizeStr
	}
}

func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func firstText(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func openWithXDG(target string) {
	if p, err := exec.LookPath("xdg-open"); err == nil {
		_ = exec.Command(p, target).Start()
	}
}
