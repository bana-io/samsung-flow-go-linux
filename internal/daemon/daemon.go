package daemon

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/bluetooth"
	"github.com/bana-io/samsung-flow-go-linux/internal/clipboard"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
	"github.com/bana-io/samsung-flow-go-linux/internal/ipc"
	"github.com/bana-io/samsung-flow-go-linux/internal/notifications"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/auth"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/discovery"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/session"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
	"github.com/bana-io/samsung-flow-go-linux/internal/transfer"
)

// Options configures the samsung-flowd Service instance.
type Options struct {
	Paths       store.Paths
	Local       *identity.LocalIdentity
	Logger      *slog.Logger
	Notifier    notifications.DesktopNotifier
	SystemClip  clipboard.SystemClipboard
	DisableMDNS bool
}

// Service is the samsung-flowd background daemon orchestrating discovery, pairing, session, transfers, notifications, and clipboard.
type Service struct {
	paths      store.Paths
	local      identity.LocalIdentity
	log        *slog.Logger
	cfgStore   *store.ConfigStore
	repo       *store.Repository
	flowKeys   *store.FlowKeyManager
	authClient *auth.Client
	ipcServer  *ipc.Server

	transferMgr *transfer.Manager
	notiMgr     *notifications.Manager
	clipCtrl    *clipboard.Controller

	mu              sync.Mutex
	state           ipc.ConnectionState
	activeDev       *store.PairedDevice
	activeTransport string
	activeSess      *session.Session
	sessionKey      [32]byte
	localBindIP     string
	doNotDisturb    bool
	pendingPIN      string
	pendingPeerName string
	pinReplyCh      chan bool
	lastErr         string
	cancelReconnect context.CancelFunc
}

// New initializes all persistent stores, feature controllers, and the Unix domain socket IPC server.
func New(opts Options) (*Service, error) {
	if err := opts.Paths.EnsureDirs(); err != nil {
		return nil, err
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	var loc identity.LocalIdentity
	if opts.Local != nil {
		loc = *opts.Local
	} else {
		loc = identity.Load()
	}

	cfgStore, err := store.LoadConfigStore(opts.Paths.ConfigFile)
	if err != nil {
		return nil, err
	}
	repo, err := store.OpenRepository(opts.Paths.DBPath)
	if err != nil {
		return nil, err
	}
	flowKeys, err := store.LoadFlowKeyManager(opts.Paths.FlowKeyFile)
	if err != nil {
		_ = repo.Close()
		return nil, err
	}

	notifier := opts.Notifier
	if notifier == nil {
		notifier = notifications.DBusNotifier{}
	}
	sysClip := opts.SystemClip
	if sysClip == nil {
		sysClip = clipboard.CommandClipboard{}
	}

	authCli := auth.NewClient(loc)
	authCli.Logger = log

	svc := &Service{
		paths:      opts.Paths,
		local:      loc,
		log:        log,
		cfgStore:   cfgStore,
		repo:       repo,
		flowKeys:   flowKeys,
		authClient: authCli,
		state:      ipc.StateDisconnected,
	}

	svc.transferMgr = transfer.NewManager(transfer.Config{
		Repo:               repo,
		SendMessage:        svc.sendSessionMessage,
		SessionKey:         svc.currentSessionKey,
		IsDynamicIVAllowed: svc.isDynamicIVAllowed,
		PeerNotiVersion:    svc.peerNotiVersion,
		LocalBindIP:        svc.currentBindIP,
		IncomingFolder:     func() string { return svc.cfgStore.Get().IncomingFolder },
		FetchOpenGraph:     true,
		OnRecordUpdated: func(uid string) {
			svc.broadcast(ipc.EventHistoryUpdated, map[string]string{"uniqueId": uid})
		},
		OnProgress: func(ev transfer.ProgressEvent) {
			svc.broadcast(ipc.EventTransferProgress, ev)
		},
	})

	svc.notiMgr = notifications.NewManager(notifications.Config{
		Repo:            repo,
		FlowKeys:        flowKeys,
		ImagesDir:       opts.Paths.ImagesDir,
		Notifier:        notifier,
		SendMessage:     svc.sendSessionMessage,
		PeerNotiVersion: svc.peerNotiVersion,
		ShowMode:        func() store.ShowNotificationMode { return svc.cfgStore.Get().ShowNotifications },
		DoNotDisturb: func() bool {
			svc.mu.Lock()
			defer svc.mu.Unlock()
			return svc.doNotDisturb
		},
		OnNotificationEvt: func(uid string) {
			svc.broadcast(ipc.EventNotificationsUpdated, map[string]string{"uniqueId": uid})
		},
		OnCallEvt: func(ev notifications.CallEvent) {
			svc.broadcast(ipc.EventCall, ev)
		},
		OnAlarmEvt: func(ev notifications.AlarmEvent) {
			svc.broadcast(ipc.EventAlarm, ev)
		},
	})

	svc.clipCtrl = clipboard.NewController(clipboard.Config{
		WorkDir:            opts.Paths.ImagesDir,
		SystemClip:         sysClip,
		SendMessage:        svc.sendSessionMessage,
		SessionKey:         svc.currentSessionKey,
		IsDynamicIVAllowed: svc.isDynamicIVAllowed,
		LocalBindIP:        svc.currentBindIP,
		OnStatusChanged: func(_ bool) {
			svc.broadcastState()
		},
		OnClipboardEvent: func(ev clipboard.Event) {
			svc.broadcast(ipc.EventClipboard, ev)
		},
	})

	srv, err := ipc.Listen(opts.Paths.SocketPath, svc.handleRPC)
	if err != nil {
		_ = repo.Close()
		return nil, err
	}
	svc.ipcServer = srv
	return svc, nil
}

// SocketPath returns the Unix domain socket path where samsung-flowd listens.
func (s *Service) SocketPath() string {
	return s.paths.SocketPath
}

// Run serves IPC requests until ctx is canceled, optionally auto-connecting to the last paired device.
func (s *Service) Run(ctx context.Context, autoConnect bool) error {
	if autoConnect {
		cfg := s.cfgStore.Get()
		if cfg.LastConnectedDeviceID != "" {
			go func() {
				cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				if err := s.ConnectPaired(cctx, cfg.LastConnectedDeviceID); err != nil {
					s.log.Info("auto-connect skipped", "err", err)
				}
			}()
		}
	}
	return s.ipcServer.Serve(ctx)
}

// Close shuts down active sessions, sockets, IPC server, and SQLite database.
func (s *Service) Close() error {
	s.Disconnect()
	if s.ipcServer != nil {
		_ = s.ipcServer.Close()
	}
	if s.repo != nil {
		return s.repo.Close()
	}
	return nil
}

// Snapshot returns the current DaemonState.
func (s *Service) Snapshot() ipc.DaemonState {
	s.mu.Lock()
	var activeCopy *store.PairedDevice
	if s.activeDev != nil {
		cp := *s.activeDev
		activeCopy = &cp
	}
	hdmi := false
	if s.activeSess != nil {
		hdmi = s.activeSess.IsHdmiConnected()
	}
	st := ipc.DaemonState{
		State:           s.state,
		ActiveDevice:    activeCopy,
		Transport:       s.activeTransport,
		IsClipboardOn:   s.clipCtrl.IsEnabled(),
		IsDoNotDisturb:  s.doNotDisturb,
		IsHdmiConnected: hdmi,
		PendingPIN:      s.pendingPIN,
		PendingPeerName: s.pendingPeerName,
		LastError:       s.lastErr,
		Local:           s.local,
		Settings:        s.cfgStore.Get(),
	}
	s.mu.Unlock()
	return st
}

// ScanDevices discovers nearby phones/tablets over Wi-Fi (UDP + mDNS) and Classic Bluetooth (BlueZ).
func (s *Service) ScanDevices(ctx context.Context, duration time.Duration) ([]discovery.DiscoveredDevice, error) {
	if duration <= 0 {
		duration = 4 * time.Second
	}
	s.log.Info("scanning for nearby devices", "duration", duration)
	s.setStateIfIdle(ipc.StateScanning, "")
	defer s.restoreIdleAfterScan()

	scanCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()

	var out []discovery.DiscoveredDevice
	seen := make(map[string]bool)

	wifiDevs, err := discovery.Scan(scanCtx, discovery.ScanOptions{
		Local:         s.local,
		Interval:      1 * time.Second,
		MaxBroadcasts: max(int(duration/time.Second), 2),
		EnableMDNS:    true,
	})
	if err != nil {
		s.log.Warn("UDP scan warning", "err", err)
	}
	for _, d := range wifiDevs {
		seen[d.DeviceID] = true
		out = append(out, d)
	}

	if btDevs, btErr := bluetooth.ListBlueZDevices(); btErr == nil {
		for _, bd := range btDevs {
			if !bd.IsPhoneOrTablet() {
				continue
			}
			btID := strings.ReplaceAll(bd.MAC, ":", "")
			if len(btID) > 8 {
				btID = btID[len(btID)-8:]
			}
			if seen[btID] {
				continue
			}
			out = append(out, discovery.DiscoveredDevice{
				DeviceID:   btID,
				DeviceName: bd.Name,
				DeviceKind: discovery.DevicePhone,
				Address:    bd.MAC,
				Transport:  "bluetooth",
				LastSeen:   time.Now(),
			})
		}
	}
	s.log.Info("device scan complete", "count", len(out))
	return out, nil
}

// PairDevice pairs with a discovered phone/tablet, emitting EventPINRequired for UI confirmation,
// then immediately establishes the encrypted Notification session!
func (s *Service) PairDevice(ctx context.Context, target discovery.DiscoveredDevice) error {
	s.log.Info("starting pairing",
		"deviceName", target.DeviceName,
		"deviceId", target.DeviceID,
		"address", target.Address,
		"authPort", target.AuthPort,
		"notiPort", target.NotiPort,
		"transport", target.Transport,
	)
	s.Disconnect()
	s.mu.Lock()
	s.state = ipc.StatePairing
	s.lastErr = ""
	s.pendingPIN = ""
	s.pendingPeerName = target.DeviceName
	pinCh := make(chan bool, 1)
	s.pinReplyCh = pinCh
	s.mu.Unlock()
	s.broadcastState()

	onPIN := func(pCtx context.Context, pin, peerName string) (bool, error) {
		if peerName == "" {
			peerName = target.DeviceName
		}
		s.log.Info("pairing PIN required", "peerName", peerName, "pin", pin)
		s.mu.Lock()
		s.pendingPIN = pin
		s.pendingPeerName = peerName
		s.mu.Unlock()
		s.broadcastState()
		s.broadcast(ipc.EventPINRequired, ipc.PINPromptPayload{PIN: pin, DeviceName: peerName})

		select {
		case accept := <-pinCh:
			s.log.Info("pairing PIN user decision", "peerName", peerName, "accepted", accept)
			return accept, nil
		case <-pCtx.Done():
			return false, pCtx.Err()
		}
	}

	var (
		authRes *auth.AuthResult
		err     error
	)
	if target.Transport == "bluetooth" {
		btConn, dErr := bluetooth.DialServiceUUID(ctx, target.Address, bluetooth.UUIDAuthPCTrigger)
		if dErr != nil {
			s.failState(dErr)
			return dErr
		}
		authRes, err = s.authClient.PairConn(ctx, btConn, onPIN)
		_ = btConn.Close()
	} else {
		port := target.AuthPort
		if port <= 0 {
			port = discovery.DefaultAuthPort
		}
		addr := net.JoinHostPort(target.Address, fmt.Sprintf("%d", port))
		authRes, err = s.authClient.Pair(ctx, addr, onPIN)
	}

	s.mu.Lock()
	s.pendingPIN = ""
	s.pendingPeerName = ""
	s.pinReplyCh = nil
	s.mu.Unlock()

	if err != nil {
		s.failState(err)
		return err
	}

	paired := store.PairedDevice{
		DeviceID:        authRes.DeviceID,
		DeviceName:      firstNonEmptyStr(authRes.DeviceName, target.DeviceName),
		DeviceType:      max(authRes.DeviceType, int(target.DeviceKind)),
		RemoteAddress:   target.Address,
		BluetoothMAC:    authRes.MACAddress,
		AuthKeyHex:      hex.EncodeToString(authRes.AuthKey[:]),
		ProtocolVersion: authRes.ProtocolVersion,
		PairedAt:        time.Now(),
		LastConnectedAt: time.Now(),
	}
	if target.Transport == "bluetooth" {
		paired.BluetoothMAC = target.Address
	}
	if err := s.cfgStore.UpsertPairedDevice(paired); err != nil {
		s.failState(err)
		return err
	}

	notiPort := authRes.NotiWiFiPort
	if notiPort <= 0 {
		notiPort = target.NotiPort
	}
	if err := s.openNotificationSession(ctx, paired, target.Transport, target.Address, notiPort, authRes.FinalSessionKey, authRes.ProtocolVersion); err != nil {
		s.failState(err)
		return err
	}
	s.log.Info("pairing and session established", "deviceId", paired.DeviceID, "deviceName", paired.DeviceName, "transport", target.Transport, "protocolVersion", authRes.ProtocolVersion)
	return nil
}

// ConfirmPIN delivers the user's Accept / Cancel decision to an in-progress pairing flow.
func (s *Service) ConfirmPIN(accept bool) error {
	s.mu.Lock()
	ch := s.pinReplyCh
	s.mu.Unlock()
	if ch == nil {
		return errors.New("daemon: no pairing PIN confirmation pending")
	}
	select {
	case ch <- accept:
	default:
	}
	return nil
}

// ConnectPaired authenticates and opens a session with an already-paired device.
func (s *Service) ConnectPaired(ctx context.Context, deviceID string) error {
	cfg := s.cfgStore.Get()
	if deviceID == "" {
		deviceID = cfg.LastConnectedDeviceID
	}
	if deviceID == "" && len(cfg.PairedDevices) > 0 {
		deviceID = cfg.PairedDevices[0].DeviceID
	}
	dev, ok := s.cfgStore.FindPairedDevice(deviceID)
	if !ok {
		return fmt.Errorf("daemon: unknown paired device %q", deviceID)
	}

	s.log.Info("connecting to paired device", "deviceId", dev.DeviceID, "deviceName", dev.DisplayName(), "preferredTransport", cfg.ConnectionType)
	s.Disconnect()
	s.mu.Lock()
	s.state = ipc.StateConnecting
	s.lastErr = ""
	s.mu.Unlock()
	s.broadcastState()

	if err := s.connectOnce(ctx, dev, cfg.ConnectionType); err != nil {
		s.failState(err)
		return err
	}
	return nil
}

func (s *Service) connectOnce(ctx context.Context, dev store.PairedDevice, prefTransport store.ConnectionType) error {
	authKey, err := dev.AuthKey()
	if err != nil {
		return err
	}

	useBT := prefTransport == store.ConnectionBluetooth && dev.BluetoothMAC != "" && dev.BluetoothMAC != identity.FallbackBluetoothMAC
	if useBT {
		btConn, dErr := bluetooth.DialServiceUUID(ctx, dev.BluetoothMAC, bluetooth.UUIDAuthPCTrigger)
		if dErr != nil {
			return dErr
		}
		res, aErr := s.authClient.AuthenticateConn(ctx, btConn, authKey, false)
		_ = btConn.Close()
		if aErr != nil {
			return aErr
		}
		dev.LastConnectedAt = time.Now()
		_ = s.cfgStore.UpsertPairedDevice(dev)
		return s.openNotificationSession(ctx, dev, "bluetooth", dev.BluetoothMAC, 0, res.FinalSessionKey, res.ProtocolVersion)
	}

	// Wi-Fi / LAN: probe dynamic ports via targeted UDP scan if not localhost/unit-test port, falling back to stored RemoteAddress
	remoteHost := dev.RemoteAddress
	authPort := discovery.DefaultAuthPort
	notiPort := discovery.DefaultNotiPort

	if h, pStr, splitErr := net.SplitHostPort(dev.RemoteAddress); splitErr == nil {
		remoteHost = h
		_, _ = fmt.Sscanf(pStr, "%d", &authPort)
	} else {
		discCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		found, _ := discovery.Scan(discCtx, discovery.ScanOptions{
			Local:          s.local,
			TargetDeviceID: dev.DeviceID,
			Interval:       800 * time.Millisecond,
			MaxBroadcasts:  2,
			EnableMDNS:     true,
		})
		cancel()
		if len(found) > 0 {
			remoteHost = found[0].Address
			authPort = found[0].AuthPort
			notiPort = found[0].NotiPort
		}
	}
	if remoteHost == "" {
		return errors.New("daemon: phone not found on LAN; ensure Samsung Flow is open on your phone")
	}

	authAddr := net.JoinHostPort(remoteHost, fmt.Sprintf("%d", authPort))
	res, err := s.authClient.Authenticate(ctx, authAddr, authKey, false)
	if err != nil {
		return err
	}
	if res.NotiWiFiPort > 0 {
		notiPort = res.NotiWiFiPort
	}
	dev.RemoteAddress = remoteHost
	dev.ProtocolVersion = res.ProtocolVersion
	dev.LastConnectedAt = time.Now()
	_ = s.cfgStore.UpsertPairedDevice(dev)

	return s.openNotificationSession(ctx, dev, "wifi", remoteHost, notiPort, res.FinalSessionKey, res.ProtocolVersion)
}

func (s *Service) openNotificationSession(ctx context.Context, dev store.PairedDevice, transport, remoteHost string, notiPort int, sessKey [32]byte, authVer int) error {
	var (
		conn      net.Conn
		err       error
		keepAlive bool
		bindIP    string
	)
	s.log.Info("opening notification session", "deviceId", dev.DeviceID, "transport", transport, "remoteHost", remoteHost, "notiPort", notiPort)
	if transport == "bluetooth" {
		conn, err = bluetooth.DialServiceUUID(ctx, remoteHost, bluetooth.UUIDNotification)
		keepAlive = false
	} else {
		if notiPort <= 0 {
			notiPort = discovery.DefaultNotiPort
		}
		dialer := net.Dialer{Timeout: 10 * time.Second}
		conn, err = dialer.DialContext(ctx, "tcp", net.JoinHostPort(remoteHost, fmt.Sprintf("%d", notiPort)))
		keepAlive = true
		bindIP, _ = identity.LocalIPForPeer(remoteHost)
	}
	if err != nil {
		return fmt.Errorf("daemon: connect notification channel: %w", err)
	}

	// Refresh latest saved preferences (such as IsClipboardOn)
	if latest, ok := s.cfgStore.FindPairedDevice(dev.DeviceID); ok {
		dev = latest
	}

	sess, err := session.Start(ctx, conn, session.Config{
		Local:             s.local,
		SessionKey:        sessKey,
		TargetAuthVersion: authVer,
		KeepAliveEnabled:  keepAlive,
		OnReady: func(readySess *session.Session) {
			devCopy := dev
			s.mu.Lock()
			s.activeSess = readySess
			s.activeDev = &devCopy
			s.activeTransport = transport
			s.sessionKey = sessKey
			s.localBindIP = bindIP
			s.state = ipc.StateConnected
			s.lastErr = ""
			s.mu.Unlock()
			s.log.Info("session connected", "deviceId", dev.DeviceID, "deviceName", dev.DisplayName(), "transport", transport)
		},
		OnMessage: func(msg session.FlowMessage) {
			s.dispatchSessionMessage(context.Background(), msg)
		},
		OnHdmiChanged: func(_ bool) {
			s.broadcastState()
		},
		OnClosed: func(reason session.CloseReason, closeErr error) {
			s.onSessionClosed(dev, transport, reason, closeErr)
		},
	})
	if err != nil {
		return err
	}
	_ = sess
	s.broadcastState()

	if dev.IsClipboardOn {
		go func() {
			cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = s.clipCtrl.Start(cctx)
		}()
	}
	return nil
}

func (s *Service) onSessionClosed(dev store.PairedDevice, transport string, reason session.CloseReason, closeErr error) {
	s.log.Info("session closed", "deviceId", dev.DeviceID, "transport", transport, "reason", reason, "err", closeErr)
	s.clipCtrl.Stop(false)
	s.transferMgr.Close()

	s.mu.Lock()
	s.activeSess = nil
	if reason == session.CloseNormal {
		s.state = ipc.StateDisconnected
		s.mu.Unlock()
		s.broadcastState()
		return
	}
	if reason == session.CloseEnrollmentDeleted {
		s.activeDev = nil
		s.state = ipc.StateDisconnected
		s.lastErr = "Device enrollment removed on phone"
		s.mu.Unlock()
		_ = s.cfgStore.RemovePairedDevice(dev.DeviceID)
		s.broadcastState()
		return
	}
	if reason == session.CloseSessionExpired || reason == session.CloseDecryptionError {
		s.state = ipc.StateDisconnected
		if closeErr != nil {
			s.lastErr = closeErr.Error()
		}
		s.mu.Unlock()
		s.broadcastState()
		return
	}

	// Unexpected transport/watchdog drop -> run 65s Reconnector!
	rCtx, cancel := context.WithCancel(context.Background())
	s.cancelReconnect = cancel
	s.state = ipc.StateReconnecting
	s.mu.Unlock()
	s.broadcastState()

	pref := store.ConnectionWiFi
	if transport == "bluetooth" {
		pref = store.ConnectionBluetooth
	}
	err := session.RunReconnector(rCtx, session.ReconnectOptions{
		IsBluetooth: transport == "bluetooth",
		AttemptConnect: func(attemptCtx context.Context, _ int) error {
			return s.connectOnce(attemptCtx, dev, pref)
		},
	})
	if err != nil && rCtx.Err() == nil {
		s.failState(err)
	}
}

// Disconnect intentionally closes any active session or reconnection loop.
func (s *Service) Disconnect() {
	s.mu.Lock()
	if s.cancelReconnect != nil {
		s.cancelReconnect()
		s.cancelReconnect = nil
	}
	sess := s.activeSess
	s.activeSess = nil
	s.state = ipc.StateDisconnected
	s.mu.Unlock()

	s.clipCtrl.Stop(true)
	s.transferMgr.Close()
	if sess != nil {
		_ = sess.Close()
	}
	s.broadcastState()
}

func (s *Service) dispatchSessionMessage(ctx context.Context, msg session.FlowMessage) {
	switch msg.Cmd {
	case session.CmdShareStart, session.CmdShareStop, session.CmdSocketTransferStart, session.CmdSocketTransferCompleted:
		s.transferMgr.HandleMessage(ctx, msg)
	case session.CmdDeviceNotificationEvent, session.CmdRemoveNotification, session.CmdReplyFailed, session.CmdCall, session.CmdAlarm:
		s.notiMgr.HandleMessage(msg)
	case session.CmdClipdataSync:
		s.clipCtrl.HandleMessage(msg)
	}
}

func (s *Service) handleRPC(ctx context.Context, method string, rawParams json.RawMessage) (any, error) {
	switch method {
	case ipc.MethodStatus:
		return s.Snapshot(), nil

	case ipc.MethodScan:
		var p ipc.ScanParams
		if len(rawParams) > 0 {
			_ = json.Unmarshal(rawParams, &p)
		}
		devs, err := s.ScanDevices(ctx, time.Duration(p.DurationMs)*time.Millisecond)
		if err != nil {
			return nil, err
		}
		return ipc.ScanResult{Devices: devs}, nil

	case ipc.MethodPair:
		var p ipc.PairParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		// Run PairDevice asynchronously if caller wants event-driven PIN prompt, OR wait if PIN is handled via another client!
		// Running asynchronously lets the Qt 6 UI trigger "pair", immediately return to its event loop, receive "pin_required", and call "confirm_pin"!
		go func() {
			pCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			if err := s.PairDevice(pCtx, p.Device); err != nil {
				s.log.Warn("pairing failed", "err", err)
			}
		}()
		return s.Snapshot(), nil

	case ipc.MethodConfirmPIN:
		var p ipc.ConfirmPINParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return nil, s.ConfirmPIN(p.Accept)

	case ipc.MethodConnect:
		var p ipc.ConnectParams
		if len(rawParams) > 0 {
			_ = json.Unmarshal(rawParams, &p)
		}
		if err := s.ConnectPaired(ctx, p.DeviceID); err != nil {
			return nil, err
		}
		return s.Snapshot(), nil

	case ipc.MethodDisconnect:
		s.Disconnect()
		return s.Snapshot(), nil

	case ipc.MethodRenameDevice:
		var p ipc.RenameDeviceParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		err := s.cfgStore.Update(func(sd *store.SettingsData) {
			for i := range sd.PairedDevices {
				if strings.EqualFold(sd.PairedDevices[i].DeviceID, p.DeviceID) {
					sd.PairedDevices[i].CustomName = strings.TrimSpace(p.Name)
				}
			}
		})
		if err != nil {
			return nil, err
		}
		s.refreshActiveDeviceMeta()
		s.broadcastState()
		return s.Snapshot(), nil

	case ipc.MethodDeregisterDevice:
		var p ipc.DeviceIDParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		s.mu.Lock()
		isCurrent := s.activeDev != nil && strings.EqualFold(s.activeDev.DeviceID, p.DeviceID)
		s.mu.Unlock()
		if isCurrent {
			s.Disconnect()
		}
		if err := s.cfgStore.RemovePairedDevice(p.DeviceID); err != nil {
			return nil, err
		}
		s.broadcastState()
		return s.Snapshot(), nil

	case ipc.MethodUpdateSettings:
		var p ipc.UpdateSettingsParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if p.DoNotDisturb != nil {
			s.mu.Lock()
			s.doNotDisturb = *p.DoNotDisturb
			s.mu.Unlock()
		}
		err := s.cfgStore.Update(func(sd *store.SettingsData) {
			if p.ConnectionType != nil {
				sd.ConnectionType = *p.ConnectionType
			}
			if p.ShowNotifications != nil {
				sd.ShowNotifications = *p.ShowNotifications
			}
			if p.DisplayMode != nil {
				sd.DisplayMode = *p.DisplayMode
			}
			if p.IncomingFolder != nil && strings.TrimSpace(*p.IncomingFolder) != "" {
				sd.IncomingFolder = strings.TrimSpace(*p.IncomingFolder)
			}
			if p.SendWithEnter != nil {
				sd.SendWithEnter = *p.SendWithEnter
			}
			if p.BlockClipboardToast != nil {
				sd.BlockClipboardToast = *p.BlockClipboardToast
			}
		})
		if err != nil {
			return nil, err
		}
		s.broadcastState()
		return s.Snapshot(), nil

	case ipc.MethodListHistory:
		var p ipc.ListParams
		if len(rawParams) > 0 {
			_ = json.Unmarshal(rawParams, &p)
		}
		return s.repo.ListFlowHistory(p.Limit)

	case ipc.MethodSendText:
		var p ipc.SendTextParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return s.transferMgr.SendTextOrURL(ctx, p.Text)

	case ipc.MethodSendFiles:
		var p ipc.SendFilesParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return s.transferMgr.SendFiles(context.Background(), p.Paths)

	case ipc.MethodCancelTransfer:
		var p ipc.CancelTransferParams
		if len(rawParams) > 0 {
			_ = json.Unmarshal(rawParams, &p)
		}
		return nil, s.transferMgr.CancelTransfer(p.TargetID)

	case ipc.MethodDeleteRecords:
		var p ipc.DeleteRecordsParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if err := s.repo.DeleteByUniqueIDs(p.UniqueIDs); err != nil {
			return nil, err
		}
		s.broadcast(ipc.EventHistoryUpdated, nil)
		s.broadcast(ipc.EventNotificationsUpdated, nil)
		return nil, nil

	case ipc.MethodListNotifications:
		var p ipc.ListParams
		if len(rawParams) > 0 {
			_ = json.Unmarshal(rawParams, &p)
		}
		return s.repo.ListNotifications(p.Filter, p.IncludeRemoved, p.Limit)

	case ipc.MethodListThread:
		var p ipc.ThreadParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		_ = s.repo.MarkThreadRead(p.Tag)
		return s.repo.ListChatThread(p.Tag)

	case ipc.MethodReply:
		var p ipc.ReplyParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return s.notiMgr.SendReply(p.Tag, p.Group, p.PackageName, p.AppName, p.Text)

	case ipc.MethodDismissNoti:
		var p ipc.DismissParams
		if len(rawParams) > 0 {
			_ = json.Unmarshal(rawParams, &p)
		}
		return nil, s.notiMgr.Dismiss(p.Key)

	case ipc.MethodSetAppMute:
		var p ipc.MuteAppParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return nil, s.notiMgr.SetAppMute(p.Tag, p.PackageName, p.Mute)

	case ipc.MethodRespondAlarm:
		var p ipc.RespondAlarmParams
		if len(rawParams) > 0 {
			_ = json.Unmarshal(rawParams, &p)
		}
		return nil, s.notiMgr.RespondAlarm(p.Snooze)

	case ipc.MethodSetClipboardSync:
		var p ipc.SetClipboardParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		s.mu.Lock()
		devID := ""
		if s.activeDev != nil {
			devID = s.activeDev.DeviceID
		}
		s.mu.Unlock()
		if devID != "" {
			_ = s.cfgStore.Update(func(sd *store.SettingsData) {
				for i := range sd.PairedDevices {
					if strings.EqualFold(sd.PairedDevices[i].DeviceID, devID) {
						sd.PairedDevices[i].IsClipboardOn = p.Enabled
					}
				}
			})
		}
		if p.Enabled {
			if err := s.clipCtrl.Start(ctx); err != nil {
				return nil, err
			}
		} else {
			s.clipCtrl.Stop(true)
		}
		s.broadcastState()
		return s.Snapshot(), nil

	case ipc.MethodPushClipboard:
		var p ipc.PushClipboardParams
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if len(p.ImagePNG) > 0 {
			return nil, s.clipCtrl.PushImagePNG(p.ImagePNG)
		}
		return nil, s.clipCtrl.PushText(p.Text)

	default:
		return nil, fmt.Errorf("daemon: unknown RPC method %q", method)
	}
}

func (s *Service) sendSessionMessage(msg session.FlowMessage) error {
	s.mu.Lock()
	sess := s.activeSess
	s.mu.Unlock()
	if sess == nil {
		return errors.New("daemon: not connected to phone")
	}
	return sess.Send(msg)
}

func (s *Service) currentSessionKey() [32]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionKey
}

func (s *Service) isDynamicIVAllowed() bool {
	s.mu.Lock()
	sess := s.activeSess
	s.mu.Unlock()
	if sess == nil {
		return true
	}
	return sess.IsDynamicIVAllowed()
}

func (s *Service) peerNotiVersion() int {
	s.mu.Lock()
	sess := s.activeSess
	s.mu.Unlock()
	if sess == nil {
		return session.NotificationProtocolVersion
	}
	return sess.PeerVersion()
}

func (s *Service) currentBindIP() string {
	s.mu.Lock()
	ip := s.localBindIP
	s.mu.Unlock()
	if ip != "" {
		return ip
	}
	return "127.0.0.1"
}

func (s *Service) setStateIfIdle(st ipc.ConnectionState, lastErr string) {
	s.mu.Lock()
	if s.state == ipc.StateDisconnected {
		s.state = st
		s.lastErr = lastErr
	}
	s.mu.Unlock()
	s.broadcastState()
}

func (s *Service) restoreIdleAfterScan() {
	s.mu.Lock()
	if s.state == ipc.StateScanning {
		s.state = ipc.StateDisconnected
	}
	s.mu.Unlock()
	s.broadcastState()
}

func (s *Service) failState(err error) {
	s.log.Error("connection state failed", "err", err)
	s.mu.Lock()
	s.activeSess = nil
	s.state = ipc.StateDisconnected
	if err != nil {
		s.lastErr = err.Error()
	}
	s.mu.Unlock()
	s.broadcastState()
}

func (s *Service) refreshActiveDeviceMeta() {
	s.mu.Lock()
	if s.activeDev != nil {
		if latest, ok := s.cfgStore.FindPairedDevice(s.activeDev.DeviceID); ok {
			s.activeDev = &latest
		}
	}
	s.mu.Unlock()
}

func (s *Service) broadcastState() {
	s.broadcast(ipc.EventStateChanged, s.Snapshot())
}

func (s *Service) broadcast(evType string, payload any) {
	if s.ipcServer != nil {
		s.ipcServer.Broadcast(evType, payload)
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
