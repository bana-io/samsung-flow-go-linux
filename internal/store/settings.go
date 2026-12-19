package store

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const AppSlug = "samsung-flow"

// ConnectionType matches Samsung.SamsungFlow.Settings.SamsungFlowConnectionType.
type ConnectionType int

const (
	ConnectionBluetooth ConnectionType = 0
	ConnectionWiFi      ConnectionType = 1
	ConnectionUSB       ConnectionType = 2
)

func (c ConnectionType) String() string {
	switch c {
	case ConnectionBluetooth:
		return "bluetooth"
	case ConnectionUSB:
		return "usb"
	default:
		return "wifi"
	}
}

// ShowNotificationMode matches SamsungFlowShowNotificationType.
type ShowNotificationMode int

const (
	ShowNotificationsAll        ShowNotificationMode = 0
	ShowNotificationsBannerOnly ShowNotificationMode = 1
	ShowNotificationsCenterOnly ShowNotificationMode = 2
)

// DisplayMode matches SamsungFlowDisplayModeType.
type DisplayMode int

const (
	DisplayModeSystem DisplayMode = 0
	DisplayModeDark   DisplayMode = 1
	DisplayModeLight  DisplayMode = 2
)

// Paths resolves XDG Base Directory locations for Samsung Flow configuration, persistent data, and IPC sockets.
type Paths struct {
	ConfigDir   string
	DataDir     string
	RuntimeDir  string
	SocketPath  string
	DBPath      string
	ConfigFile  string
	FlowKeyFile string
	ImagesDir   string
}

// DefaultPaths returns standard Linux XDG paths for Samsung Flow.
func DefaultPaths() Paths {
	home, _ := os.UserHomeDir()
	cfgBase := os.Getenv("XDG_CONFIG_HOME")
	if cfgBase == "" {
		cfgBase = filepath.Join(home, ".config")
	}
	dataBase := os.Getenv("XDG_DATA_HOME")
	if dataBase == "" {
		dataBase = filepath.Join(home, ".local", "share")
	}
	runBase := os.Getenv("XDG_RUNTIME_DIR")
	if runBase == "" {
		runBase = filepath.Join(os.TempDir(), fmt.Sprintf("samsung-flow-%d", os.Getuid()))
	}

	cfgDir := filepath.Join(cfgBase, AppSlug)
	dataDir := filepath.Join(dataBase, AppSlug)
	runDir := filepath.Join(runBase, AppSlug)

	return Paths{
		ConfigDir:   cfgDir,
		DataDir:     dataDir,
		RuntimeDir:  runDir,
		SocketPath:  filepath.Join(runDir, "daemon.sock"),
		DBPath:      filepath.Join(dataDir, "Notifications.db"),
		ConfigFile:  filepath.Join(cfgDir, "settings.json"),
		FlowKeyFile: filepath.Join(dataDir, "FlowKeyList.json"),
		ImagesDir:   filepath.Join(dataDir, "images"),
	}
}

// PathsInRoot constructs isolated Paths rooted inside rootDir (used for testing or custom --state-dir).
func PathsInRoot(rootDir string) Paths {
	cfgDir := filepath.Join(rootDir, "config")
	dataDir := filepath.Join(rootDir, "data")
	runDir := filepath.Join(rootDir, "run")
	return Paths{
		ConfigDir:   cfgDir,
		DataDir:     dataDir,
		RuntimeDir:  runDir,
		SocketPath:  filepath.Join(runDir, "daemon.sock"),
		DBPath:      filepath.Join(dataDir, "Notifications.db"),
		ConfigFile:  filepath.Join(cfgDir, "settings.json"),
		FlowKeyFile: filepath.Join(dataDir, "FlowKeyList.json"),
		ImagesDir:   filepath.Join(dataDir, "images"),
	}
}

// EnsureDirs creates all required directories with 0700 permissions.
func (p Paths) EnsureDirs() error {
	for _, dir := range []string{p.ConfigDir, p.DataDir, p.RuntimeDir, p.ImagesDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// DefaultIncomingFolder returns the default folder for received files (~/Downloads/Samsung Flow).
func DefaultIncomingFolder() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "Samsung Flow")
	}
	return filepath.Join(home, "Downloads", "Samsung Flow")
}

// PairedDevice stores enrollment credentials and per-device preferences (equivalent to CompanionDeviceInfo).
type PairedDevice struct {
	DeviceID        string    `json:"deviceId"`
	DeviceName      string    `json:"deviceName"`
	CustomName      string    `json:"customName,omitempty"`
	DeviceType      int       `json:"deviceType"`
	RemoteAddress   string    `json:"remoteAddress"`
	BluetoothMAC    string    `json:"bluetoothMac"`
	AuthKeyHex      string    `json:"authKeyHex"`
	ProtocolVersion int       `json:"protocolVersion"`
	IsClipboardOn   bool      `json:"isClipboardOn"`
	PairedAt        time.Time `json:"pairedAt"`
	LastConnectedAt time.Time `json:"lastConnectedAt"`
}

// DisplayName returns CustomName if set by user rename, otherwise DeviceName.
func (d PairedDevice) DisplayName() string {
	if strings.TrimSpace(d.CustomName) != "" {
		return d.CustomName
	}
	if strings.TrimSpace(d.DeviceName) != "" {
		return d.DeviceName
	}
	return d.DeviceID
}

// AuthKey decodes the 32-byte AuthKey (sk) from AuthKeyHex.
func (d PairedDevice) AuthKey() ([32]byte, error) {
	var out [32]byte
	raw, err := hex.DecodeString(strings.TrimSpace(d.AuthKeyHex))
	if err != nil || len(raw) != 32 {
		return out, errors.New("store: invalid 32-byte authKeyHex")
	}
	copy(out[:], raw)
	return out, nil
}

// SettingsData holds persistent Samsung Flow user settings and paired devices.
type SettingsData struct {
	ConnectionType        ConnectionType       `json:"connectionType"`
	ShowNotifications     ShowNotificationMode `json:"showNotifications"`
	DisplayMode           DisplayMode          `json:"displayMode"`
	IncomingFolder        string               `json:"incomingFolder"`
	SendWithEnter         bool                 `json:"sendWithEnter"`
	BlockClipboardToast   bool                 `json:"blockClipboardToast"`
	LastConnectedDeviceID string               `json:"lastConnectedDeviceId"`
	PairedDevices         []PairedDevice       `json:"pairedDevices"`
}

// ConfigStore manages thread-safe atomic reads and 0600 writes of SettingsData.
type ConfigStore struct {
	mu   sync.RWMutex
	path string
	data SettingsData
}

// LoadConfigStore loads SettingsData from path or initializes defaults if missing.
func LoadConfigStore(path string) (*ConfigStore, error) {
	cs := &ConfigStore{
		path: path,
		data: SettingsData{
			ConnectionType:    ConnectionWiFi,
			ShowNotifications: ShowNotificationsAll,
			DisplayMode:       DisplayModeSystem,
			IncomingFolder:    DefaultIncomingFolder(),
			SendWithEnter:     true,
		},
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if err := cs.Save(); err != nil {
				return nil, err
			}
			return cs, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, &cs.data); err != nil {
		return nil, fmt.Errorf("store: parse %s: %w", path, err)
	}
	if cs.data.IncomingFolder == "" {
		cs.data.IncomingFolder = DefaultIncomingFolder()
	}
	return cs, nil
}

// Get returns a snapshot copy of SettingsData.
func (cs *ConfigStore) Get() SettingsData {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	cp := cs.data
	cp.PairedDevices = append([]PairedDevice(nil), cs.data.PairedDevices...)
	return cp
}

// Update mutates SettingsData under lock and atomically persists it with 0600 permissions.
func (cs *ConfigStore) Update(fn func(*SettingsData)) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	fn(&cs.data)
	return cs.saveLocked()
}

// UpsertPairedDevice inserts or updates a PairedDevice and marks it as LastConnectedDeviceID.
func (cs *ConfigStore) UpsertPairedDevice(dev PairedDevice) error {
	dev.DeviceID = strings.ToUpper(strings.TrimSpace(dev.DeviceID))
	return cs.Update(func(s *SettingsData) {
		for i := range s.PairedDevices {
			if strings.EqualFold(s.PairedDevices[i].DeviceID, dev.DeviceID) {
				if dev.CustomName == "" {
					dev.CustomName = s.PairedDevices[i].CustomName
				}
				if dev.PairedAt.IsZero() {
					dev.PairedAt = s.PairedDevices[i].PairedAt
				}
				// Preserve existing IsClipboardOn preference on reconnect unless caller set it
				if !dev.IsClipboardOn && s.PairedDevices[i].IsClipboardOn {
					dev.IsClipboardOn = true
				}
				s.PairedDevices[i] = dev
				s.LastConnectedDeviceID = dev.DeviceID
				return
			}
		}
		if dev.PairedAt.IsZero() {
			dev.PairedAt = time.Now()
		}
		s.PairedDevices = append(s.PairedDevices, dev)
		s.LastConnectedDeviceID = dev.DeviceID
	})
}

// FindPairedDevice looks up an enrolled device by its 8-char hex DeviceID.
func (cs *ConfigStore) FindPairedDevice(deviceID string) (PairedDevice, bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	for _, d := range cs.data.PairedDevices {
		if strings.EqualFold(d.DeviceID, deviceID) {
			return d, true
		}
	}
	return PairedDevice{}, false
}

// RemovePairedDevice deletes an enrolled device by DeviceID.
func (cs *ConfigStore) RemovePairedDevice(deviceID string) error {
	return cs.Update(func(s *SettingsData) {
		filtered := s.PairedDevices[:0]
		for _, d := range s.PairedDevices {
			if !strings.EqualFold(d.DeviceID, deviceID) {
				filtered = append(filtered, d)
			}
		}
		s.PairedDevices = filtered
		if strings.EqualFold(s.LastConnectedDeviceID, deviceID) {
			if len(s.PairedDevices) > 0 {
				s.LastConnectedDeviceID = s.PairedDevices[0].DeviceID
			} else {
				s.LastConnectedDeviceID = ""
			}
		}
	})
}

// Save atomically persists SettingsData to disk with mode 0600.
func (cs *ConfigStore) Save() error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.saveLocked()
}

func (cs *ConfigStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(cs.path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cs.data, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicPrivate(cs.path, raw)
}

func writeAtomicPrivate(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
