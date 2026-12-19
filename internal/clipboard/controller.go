package clipboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/session"
)

const (
	ClipboardChunkSize = 512_000
	AcceptTimeout      = 30 * time.Second
)

// Event describes a clipboard update received from or sent to the phone.
type Event struct {
	Direction string `json:"direction"` // "incoming" or "outgoing"
	DataType  int    `json:"dataType"`  // 1=Text, 2=Image, 4=HTML
	Text      string `json:"text,omitempty"`
	ImagePath string `json:"imagePath,omitempty"`
}

// SystemClipboard abstracts OS/GUI clipboard access so both headless CLI tools (wl-copy/xclip)
// and the connected GTK 4 UI (GdkClipboard) can apply remote clipboard updates cleanly.
type SystemClipboard interface {
	SetText(text string) error
	SetImagePNG(pngBytes []byte) error
}

// CommandClipboard implements SystemClipboard on Wayland (wl-copy) or X11 (xclip) when no GUI client is attached.
type CommandClipboard struct{}

func (CommandClipboard) SetText(text string) error {
	if p, err := exec.LookPath("wl-copy"); err == nil {
		cmd := exec.Command(p, "--type", "text/plain;charset=utf-8")
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	}
	if p, err := exec.LookPath("xclip"); err == nil {
		cmd := exec.Command(p, "-selection", "clipboard")
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	}
	return nil
}

func (CommandClipboard) SetImagePNG(pngBytes []byte) error {
	if p, err := exec.LookPath("wl-copy"); err == nil {
		cmd := exec.Command(p, "--type", "image/png")
		cmd.Stdin = bytes.NewReader(pngBytes)
		return cmd.Run()
	}
	if p, err := exec.LookPath("xclip"); err == nil {
		cmd := exec.Command(p, "-selection", "clipboard", "-t", "image/png")
		cmd.Stdin = bytes.NewReader(pngBytes)
		return cmd.Run()
	}
	return nil
}

// Config configures the bidirectional Samsung Flow Clipboard Sync controller.
type Config struct {
	WorkDir            string
	SystemClip         SystemClipboard
	SendMessage        func(msg session.FlowMessage) error
	SessionKey         func() [32]byte
	IsDynamicIVAllowed func() bool
	LocalBindIP        func() string
	AcceptTimeout      time.Duration
	OnStatusChanged    func(enabled bool)
	OnClipboardEvent   func(ev Event)
}

// Controller manages the persistent CLIPBOARD TCP socket, AES-128-CTR image/HTML file streaming, and loop prevention.
type Controller struct {
	cfg Config

	mu              sync.Mutex
	enabled         bool
	listener        net.Listener
	conn            net.Conn
	ioMu            sync.Mutex
	lastAppliedHash [32]byte
	lastSentHash    [32]byte
}

// NewController constructs a Clipboard Sync Controller.
func NewController(cfg Config) *Controller {
	if cfg.AcceptTimeout <= 0 {
		cfg.AcceptTimeout = AcceptTimeout
	}
	return &Controller{cfg: cfg}
}

// IsEnabled returns whether Clipboard Sync is currently active for the session.
func (c *Controller) IsEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled
}

// Start opens the CLIPBOARD TCP server, sends RecvSocketServerOpenedCommand("CLIPBOARD"),
// awaits the phone's socket connection, and enables RecvClipdataSyncCommand(isSync=true, type=0).
func (c *Controller) Start(ctx context.Context) error {
	c.mu.Lock()
	if c.enabled && c.conn != nil {
		c.mu.Unlock()
		return nil
	}
	c.closeLocked()
	c.mu.Unlock()

	bindIP := "127.0.0.1"
	if c.cfg.LocalBindIP != nil {
		if ip := c.cfg.LocalBindIP(); ip != "" {
			bindIP = ip
		}
	}

	ln, err := net.Listen("tcp4", net.JoinHostPort(bindIP, "0"))
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port

	c.mu.Lock()
	c.listener = ln
	c.mu.Unlock()

	if err := c.cfg.SendMessage(session.NewMessage(session.CmdSocketServerOpened, &session.FlowMessageBody{
		SocketServerInfo: &session.SocketServerInfoData{
			Type:    session.SocketTypeClipboard,
			Address: bindIP,
			Port:    port,
		},
	})); err != nil {
		_ = ln.Close()
		return err
	}

	if tcpLn, ok := ln.(*net.TCPListener); ok {
		_ = tcpLn.SetDeadline(time.Now().Add(c.cfg.AcceptTimeout))
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-done:
		}
	}()
	conn, err := ln.Accept()
	close(done)
	_ = ln.Close()
	if err != nil {
		return fmt.Errorf("clipboard: accept CLIPBOARD socket: %w", err)
	}

	c.mu.Lock()
	c.conn = conn
	c.enabled = true
	c.mu.Unlock()

	if err := c.cfg.SendMessage(session.NewMessage(session.CmdClipdataSync, &session.FlowMessageBody{
		ClipboardSync: &session.ClipboardSyncDataContract{
			IsSync: true,
			Type:   session.ClipTypeStateToggle,
		},
	})); err != nil {
		c.Stop(false)
		return err
	}

	if c.cfg.OnStatusChanged != nil {
		c.cfg.OnStatusChanged(true)
	}
	return nil
}

// Stop disables Clipboard Sync and closes the CLIPBOARD socket.
func (c *Controller) Stop(sendDisable bool) {
	c.mu.Lock()
	wasEnabled := c.enabled
	c.enabled = false
	c.closeLocked()
	c.mu.Unlock()

	if wasEnabled && sendDisable {
		_ = c.cfg.SendMessage(session.NewMessage(session.CmdClipdataSync, &session.FlowMessageBody{
			ClipboardSync: &session.ClipboardSyncDataContract{
				IsSync: false,
				Type:   session.ClipTypeStateToggle,
			},
		}))
	}
	if wasEnabled && c.cfg.OnStatusChanged != nil {
		c.cfg.OnStatusChanged(false)
	}
}

func (c *Controller) closeLocked() {
	if c.listener != nil {
		_ = c.listener.Close()
		c.listener = nil
	}
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
}

// PushText transmits copied local UTF-8 text to the phone (with loop-prevention against remote-applied and duplicate text).
func (c *Controller) PushText(text string) error {
	if text == "" || !c.IsEnabled() {
		return nil
	}
	sum := sha256.Sum256([]byte(text))
	c.mu.Lock()
	if sum == c.lastAppliedHash || sum == c.lastSentHash {
		c.mu.Unlock()
		return nil
	}
	c.lastSentHash = sum
	c.mu.Unlock()

	if err := c.cfg.SendMessage(session.NewMessage(session.CmdClipdataSync, &session.FlowMessageBody{
		ClipboardSync: &session.ClipboardSyncDataContract{
			IsSync:   true,
			Type:     session.ClipTypeText,
			ClipData: text,
		},
	})); err != nil {
		return err
	}
	if c.cfg.OnClipboardEvent != nil {
		c.cfg.OnClipboardEvent(Event{Direction: "outgoing", DataType: session.ClipTypeText, Text: text})
	}
	return nil
}

// PushImagePNG transmits a copied local PNG image to the phone over the persistent CLIPBOARD AES-CTR socket.
func (c *Controller) PushImagePNG(pngBytes []byte) error {
	if len(pngBytes) == 0 {
		return nil
	}
	c.mu.Lock()
	if !c.enabled || c.conn == nil {
		c.mu.Unlock()
		return errors.New("clipboard: sync socket is not connected")
	}
	sum := sha256.Sum256(pngBytes)
	if sum == c.lastAppliedHash || sum == c.lastSentHash {
		c.mu.Unlock()
		return nil
	}
	c.lastSentHash = sum
	conn := c.conn
	c.mu.Unlock()

	c.ioMu.Lock()
	defer c.ioMu.Unlock()

	ivStr, err := crypto.GenerateIVString()
	if err != nil {
		return err
	}
	ivWire := ""
	if c.isDynamicIV() {
		ivWire = ivStr
	}
	fileName := fmt.Sprintf("Clipboard_%d.png", time.Now().UnixMilli())
	if err := c.cfg.SendMessage(session.NewMessage(session.CmdClipdataSync, &session.FlowMessageBody{
		ClipboardSync: &session.ClipboardSyncDataContract{
			IsSync:   true,
			Type:     session.ClipTypeImage,
			ClipData: fmt.Sprintf("%x", sum[:4]),
			FileList: []session.FileInfoData{{
				FileName: fileName,
				FileSize: int64(len(pngBytes)),
				IVString: ivWire,
			}},
		},
	})); err != nil {
		return err
	}

	key := c.cfg.SessionKey()
	ctr, err := crypto.NewAesCtrCipherDynamic(key[:], ivStr, c.isDynamicIV())
	if err != nil {
		return err
	}
	stream := ctr.NewStream()

	buf := make([]byte, ClipboardChunkSize)
	for off := 0; off < len(pngBytes); off += ClipboardChunkSize {
		end := off + ClipboardChunkSize
		if end > len(pngBytes) {
			end = len(pngBytes)
		}
		n := end - off
		stream.XORKeyStream(buf[:n], pngBytes[off:end])
		if _, err := conn.Write(buf[:n]); err != nil {
			return err
		}
	}

	if c.cfg.OnClipboardEvent != nil {
		c.cfg.OnClipboardEvent(Event{Direction: "outgoing", DataType: session.ClipTypeImage})
	}
	return nil
}

// HandleMessage processes incoming RecvClipdataSyncCommand messages from the phone.
func (c *Controller) HandleMessage(msg session.FlowMessage) {
	if msg.Cmd != session.CmdClipdataSync || msg.Body == nil || msg.Body.ClipboardSync == nil {
		return
	}
	cs := *msg.Body.ClipboardSync
	if !cs.IsSync && cs.Type == session.ClipTypeStateToggle {
		c.Stop(false)
		return
	}

	switch cs.Type {
	case session.ClipTypeText:
		if cs.ClipData == "" {
			return
		}
		sum := sha256.Sum256([]byte(cs.ClipData))
		c.mu.Lock()
		c.lastAppliedHash = sum
		c.mu.Unlock()

		if c.cfg.SystemClip != nil {
			_ = c.cfg.SystemClip.SetText(cs.ClipData)
		}
		if c.cfg.OnClipboardEvent != nil {
			c.cfg.OnClipboardEvent(Event{Direction: "incoming", DataType: session.ClipTypeText, Text: cs.ClipData})
		}

	case session.ClipTypeImage, session.ClipTypeHTML:
		go c.receiveClipboardFiles(cs)
	}
}

func (c *Controller) receiveClipboardFiles(cs session.ClipboardSyncDataContract) {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return
	}

	c.ioMu.Lock()
	defer c.ioMu.Unlock()

	workDir := c.cfg.WorkDir
	if workDir == "" {
		workDir = filepath.Join(os.TempDir(), "samsung-flow-clipboard")
	}
	_ = os.MkdirAll(workDir, 0o700)

	var firstFileBytes []byte
	var firstFilePath string

	for _, fi := range cs.FileList {
		if fi.FileSize <= 0 {
			continue
		}
		key := c.cfg.SessionKey()
		ctr, err := crypto.NewAesCtrCipherDynamic(key[:], fi.IVString, c.isDynamicIV())
		if err != nil {
			return
		}
		stream := ctr.NewStream()

		raw := make([]byte, fi.FileSize)
		if _, err := io.ReadFull(conn, raw); err != nil {
			return
		}
		stream.XORKeyStream(raw, raw)

		safeName := filepath.Base(strings.ReplaceAll(fi.FileName, "\\", "/"))
		if safeName == "" || safeName == "." || safeName == ".." {
			safeName = fmt.Sprintf("Clipboard_%d.png", time.Now().UnixMilli())
		}
		outPath := filepath.Join(workDir, safeName)
		_ = os.WriteFile(outPath, raw, 0o600)
		if firstFilePath == "" {
			firstFilePath = outPath
			firstFileBytes = raw
		}
	}

	if cs.Type == session.ClipTypeImage && len(firstFileBytes) > 0 {
		sum := sha256.Sum256(firstFileBytes)
		c.mu.Lock()
		c.lastAppliedHash = sum
		c.mu.Unlock()
		if c.cfg.SystemClip != nil {
			_ = c.cfg.SystemClip.SetImagePNG(firstFileBytes)
		}
		if c.cfg.OnClipboardEvent != nil {
			c.cfg.OnClipboardEvent(Event{
				Direction: "incoming",
				DataType:  session.ClipTypeImage,
				ImagePath: firstFilePath,
			})
		}
	} else if cs.Type == session.ClipTypeHTML && cs.ClipData != "" {
		sum := sha256.Sum256([]byte(cs.ClipData))
		c.mu.Lock()
		c.lastAppliedHash = sum
		c.mu.Unlock()
		if c.cfg.SystemClip != nil {
			_ = c.cfg.SystemClip.SetText(cs.ClipData)
		}
		if c.cfg.OnClipboardEvent != nil {
			c.cfg.OnClipboardEvent(Event{
				Direction: "incoming",
				DataType:  session.ClipTypeHTML,
				Text:      cs.ClipData,
				ImagePath: firstFilePath,
			})
		}
	}
}

func (c *Controller) isDynamicIV() bool {
	if c.cfg.IsDynamicIVAllowed != nil {
		return c.cfg.IsDynamicIVAllowed()
	}
	return true
}
