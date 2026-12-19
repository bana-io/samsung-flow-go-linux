package transfer

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/protocol/session"
	"github.com/bana-io/samsung-flow-go-linux/internal/store"
	"github.com/bana-io/samsung-flow-go-linux/internal/uuidutil"
)

const (
	ChunkBufferSize       = 512_000 // Exact 512,000-byte chunk size in BaseSocketController
	DefaultAcceptTimeout  = 30 * time.Second
	DefaultBarrierTimeout = 20 * time.Second
)

// ProgressEvent reports live file transfer progress to IPC/UI subscribers.
type ProgressEvent struct {
	UniqueID       string                `json:"uniqueId"`
	ShareID        string                `json:"shareId"`
	FileName       string                `json:"fileName"`
	CompletedBytes int64                 `json:"completedBytes"`
	TotalBytes     int64                 `json:"totalBytes"`
	Status         store.FileShareStatus `json:"status"`
}

// Config configures the Flow History & File Transfer Manager.
type Config struct {
	Repo               *store.Repository
	SendMessage        func(msg session.FlowMessage) error
	SessionKey         func() [32]byte
	IsDynamicIVAllowed func() bool
	PeerNotiVersion    func() int
	LocalBindIP        func() string
	IncomingFolder     func() string
	AcceptTimeout      time.Duration
	BarrierTimeout     time.Duration
	FetchOpenGraph     bool
	OnRecordUpdated    func(uniqueID string)
	OnProgress         func(ev ProgressEvent)
}

// Manager implements Samsung Flow's Flow History sharing (TEXT, URL, FILE, Folder packages, and cancellation).
type Manager struct {
	cfg Config

	mu          sync.Mutex
	dataConn    net.Conn
	checkConn   net.Conn
	startWaiter map[string]chan session.SocketTransferStartData
	doneWaiter  map[string]chan session.SocketTransferCompletedData
	activeStop  context.CancelFunc
	transferMu  sync.Mutex // serializes active socket batches (matching SocketController.socketQueue)
}

// NewManager creates a new Flow History & File Transfer Manager.
func NewManager(cfg Config) *Manager {
	if cfg.AcceptTimeout <= 0 {
		cfg.AcceptTimeout = DefaultAcceptTimeout
	}
	if cfg.BarrierTimeout <= 0 {
		cfg.BarrierTimeout = DefaultBarrierTimeout
	}
	return &Manager{
		cfg:         cfg,
		startWaiter: make(map[string]chan session.SocketTransferStartData),
		doneWaiter:  make(map[string]chan session.SocketTransferCompletedData),
	}
}

// Close tears down any active transfer sockets and cancels in-flight transfers.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.activeStop != nil {
		m.activeStop()
		m.activeStop = nil
	}
	m.closeSocketsLocked()
	m.mu.Unlock()
}

func (m *Manager) closeSocketsLocked() {
	if m.dataConn != nil {
		_ = m.dataConn.Close()
		m.dataConn = nil
	}
	if m.checkConn != nil {
		_ = m.checkConn.Close()
		m.checkConn = nil
	}
}

// IsHTTPURL returns true if text is a standalone http:// or https:// URL.
func IsHTTPURL(text string) bool {
	trimmed := strings.TrimSpace(text)
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// SendTextOrURL shares plain text or a URL to the connected phone and records it in Flow History.
func (m *Manager) SendTextOrURL(ctx context.Context, text string) (*store.NotificationRecord, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, errors.New("transfer: empty text")
	}

	contentType := session.ContentTypeText
	cat := store.CategoryText
	urlStr := ""
	if IsHTTPURL(trimmed) {
		contentType = session.ContentTypeURL
		cat = store.CategoryURL
		urlStr = trimmed
	}

	nowMs := time.Now().UnixMilli()
	uniqueID := uuidutil.NewV4()
	shareID := uuidutil.NewV4()
	rec := store.NotificationRecord{
		UniqueID:           uniqueID,
		Category:           cat,
		GroupName:          store.GroupFlowHistory,
		Tag:                fmt.Sprintf("%d", nowMs),
		Content:            trimmed,
		Ticks:              nowMs,
		Count:              1,
		IsRead:             true,
		IsMine:             true,
		URL:                urlStr,
		ShareID:            shareID,
		FileTransferStatus: store.FileStatusWaitingTextURL,
	}
	if m.cfg.Repo != nil {
		if err := m.cfg.Repo.UpsertNotification(rec); err != nil {
			return nil, err
		}
	}
	m.notifyUpdated(uniqueID)

	msg := session.NewMessage(session.CmdShareStart, &session.FlowMessageBody{
		ShareContents: []session.ShareContentData{{
			ContentType:    contentType,
			TextInfo:       &session.TextInfoData{Title: "", Body: trimmed},
			ShareID:        shareID,
			IsSyncContents: false,
		}},
	})
	if err := m.cfg.SendMessage(msg); err != nil {
		return nil, err
	}

	if m.cfg.PeerNotiVersion != nil && m.cfg.PeerNotiVersion() < session.AckTextURLMinVersion {
		rec.FileTransferStatus = store.FileStatusSendCompleted
		if m.cfg.Repo != nil {
			_ = m.cfg.Repo.UpdateFileStatus(shareID, store.FileStatusSendCompleted, 0, "")
		}
		m.notifyUpdated(uniqueID)
	}

	if urlStr != "" && m.cfg.FetchOpenGraph {
		go m.populateOpenGraph(ctx, uniqueID, urlStr)
	}
	return &rec, nil
}

type preparedOutFile struct {
	shareID   string
	parentID  string
	wireName  string
	localPath string
	size      int64
	ivString  string
}

// SendFiles shares one or more local files and/or directories to the connected phone over the dual TCP FILE_SHARE sockets.
func (m *Manager) SendFiles(ctx context.Context, paths []string) (*store.NotificationRecord, error) {
	if len(paths) == 0 {
		return nil, errors.New("transfer: no files specified")
	}

	var items []preparedOutFile
	var totalBytes int64
	isFolder := false

	for _, rawPath := range paths {
		cleanPath, err := filepath.Abs(rawPath)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(cleanPath)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			isFolder = true
			folderID := uuidutil.NewV4()
			baseParent := filepath.Dir(cleanPath)
			walkErr := filepath.Walk(cleanPath, func(p string, fi os.FileInfo, wErr error) error {
				if wErr != nil {
					return wErr
				}
				if fi.IsDir() || !fi.Mode().IsRegular() {
					return nil
				}
				rel, rErr := filepath.Rel(baseParent, p)
				if rErr != nil {
					return rErr
				}
				iv, iErr := crypto.GenerateIVString()
				if iErr != nil {
					return iErr
				}
				items = append(items, preparedOutFile{
					shareID:   uuidutil.NewV4(),
					parentID:  folderID,
					wireName:  filepath.ToSlash(rel),
					localPath: p,
					size:      fi.Size(),
					ivString:  iv,
				})
				totalBytes += fi.Size()
				return nil
			})
			if walkErr != nil {
				return nil, walkErr
			}
		} else if info.Mode().IsRegular() {
			iv, iErr := crypto.GenerateIVString()
			if iErr != nil {
				return nil, iErr
			}
			items = append(items, preparedOutFile{
				shareID:   uuidutil.NewV4(),
				parentID:  "",
				wireName:  filepath.Base(cleanPath),
				localPath: cleanPath,
				size:      info.Size(),
				ivString:  iv,
			})
			totalBytes += info.Size()
		}
	}

	if len(items) == 0 {
		return nil, errors.New("transfer: no regular files found to send")
	}

	nowMs := time.Now().UnixMilli()
	uniqueID := uuidutil.NewV4()
	title := items[0].wireName
	if len(items) > 1 {
		title = fmt.Sprintf("%s and %d more", filepath.Base(items[0].localPath), len(items)-1)
	}

	fileRecs := make([]store.FileRecord, 0, len(items))
	shareList := make([]session.ShareContentData, 0, len(items))
	for _, it := range items {
		fileRecs = append(fileRecs, store.FileRecord{
			NotificationDataID: uniqueID,
			ShareID:            it.shareID,
			ParentShareID:      it.parentID,
			FileName:           filepath.Base(it.localPath),
			RelativeFilePath:   it.wireName,
			LocalPath:          it.localPath,
			FileSize:           it.size,
			FileTransferStatus: store.FileStatusWaitingToSend,
			IVString:           it.ivString,
		})
		ivForWire := ""
		if m.isDynamicIV() {
			ivForWire = it.ivString
		}
		shareList = append(shareList, session.ShareContentData{
			ContentType:    session.ContentTypeFile,
			ShareID:        it.shareID,
			ParentID:       it.parentID,
			IsSyncContents: false,
			FileInfo: &session.FileInfoData{
				FileName: it.wireName,
				FileSize: it.size,
				IVString: ivForWire,
			},
		})
	}

	rec := store.NotificationRecord{
		UniqueID:            uniqueID,
		Category:            store.CategoryFile,
		GroupName:           store.GroupFlowHistory,
		Tag:                 fmt.Sprintf("%d", nowMs),
		Title:               title,
		Content:             items[0].localPath,
		Ticks:               nowMs,
		Count:               len(items),
		IsRead:              true,
		IsMine:              true,
		ShareID:             items[0].shareID,
		FileSize:            totalBytes,
		FileTransferStatus:  store.FileStatusWaitingToSend,
		LocalFilePath:       items[0].localPath,
		IsFolderTransfer:    isFolder,
		IsMultiFileTransfer: len(items) > 1,
		Files:               fileRecs,
	}
	if m.cfg.Repo != nil {
		if err := m.cfg.Repo.UpsertNotification(rec); err != nil {
			return nil, err
		}
	}
	m.notifyUpdated(uniqueID)

	// Pre-register start & completion channels before sending ShareStart so rapid phone responses are never missed!
	for _, it := range items {
		m.registerWaiters(it.shareID)
	}

	go m.runOutgoingBatch(ctx, uniqueID, items, shareList)
	return &rec, nil
}

func (m *Manager) runOutgoingBatch(parentCtx context.Context, uniqueID string, items []preparedOutFile, shareList []session.ShareContentData) {
	m.transferMu.Lock()
	defer m.transferMu.Unlock()

	ctx, cancel := context.WithCancel(parentCtx)
	m.mu.Lock()
	m.activeStop = cancel
	m.mu.Unlock()
	defer func() {
		cancel()
		for _, it := range items {
			m.clearWaiters(it.shareID)
		}
	}()

	// Announce ShareStart and ensure FILE_SHARE + FILE_SHARE_CONNECTION_CHECK TCP servers are connected.
	if err := m.cfg.SendMessage(session.NewMessage(session.CmdShareStart, &session.FlowMessageBody{
		ShareContents: shareList,
	})); err != nil {
		m.failOutgoing(uniqueID, items)
		return
	}

	dataConn, err := m.ensureTransferSockets(ctx)
	if err != nil {
		m.failOutgoing(uniqueID, items)
		return
	}

	for idx, it := range items {
		remainCnt := len(items) - 1 - idx
		if err := m.sendSingleFile(ctx, dataConn, uniqueID, it, remainCnt); err != nil {
			m.failOutgoing(uniqueID, items[idx:])
			m.mu.Lock()
			m.closeSocketsLocked()
			m.mu.Unlock()
			return
		}
	}

	m.mu.Lock()
	m.closeSocketsLocked()
	m.mu.Unlock()
}

func (m *Manager) sendSingleFile(ctx context.Context, conn net.Conn, uniqueID string, it preparedOutFile, remainCnt int) error {
	startCh, doneCh := m.getWaiters(it.shareID)

	// Step 3a: Send RecvSocketTransferStartCommand(offset=0) and await peer's start + resume offset.
	if err := m.cfg.SendMessage(session.NewMessage(session.CmdSocketTransferStart, &session.FlowMessageBody{
		SocketTransferStart: &session.SocketTransferStartData{
			ShareID:   it.shareID,
			Offset:    0,
			RemainCnt: remainCnt,
		},
	})); err != nil {
		return err
	}

	var peerStart session.SocketTransferStartData
	select {
	case peerStart = <-startCh:
	case <-time.After(m.cfg.BarrierTimeout):
		return errors.New("transfer: timed out waiting for peer SocketTransferStart")
	case <-ctx.Done():
		return ctx.Err()
	}

	offset := peerStart.Offset
	if offset < 0 {
		offset = 0
	}
	if offset > it.size {
		offset = it.size
	}

	f, err := os.Open(it.localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return err
		}
	}

	key := m.cfg.SessionKey()
	ctr, err := crypto.NewAesCtrCipherDynamic(key[:], it.ivString, m.isDynamicIV())
	if err != nil {
		return err
	}
	stream := ctr.NewStream()

	m.updateProgress(uniqueID, it.shareID, it.wireName, offset, it.size, store.FileStatusSending, it.localPath)

	buf := make([]byte, ChunkBufferSize)
	sent := offset
	for sent < it.size {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		toRead := int64(len(buf))
		if rem := it.size - sent; rem < toRead {
			toRead = rem
		}
		n, rErr := f.Read(buf[:toRead])
		if n > 0 {
			stream.XORKeyStream(buf[:n], buf[:n])
			if _, wErr := conn.Write(buf[:n]); wErr != nil {
				return wErr
			}
			sent += int64(n)
			m.updateProgress(uniqueID, it.shareID, it.wireName, sent, it.size, store.FileStatusSending, it.localPath)
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) && sent == it.size {
				break
			}
			return rErr
		}
	}

	// Step 3c: Send RecvSocketTransferCompletedCommand(isSend=true) and wait for peer's completion ACK.
	if err := m.cfg.SendMessage(session.NewMessage(session.CmdSocketTransferCompleted, &session.FlowMessageBody{
		SocketTransferCompleted: &session.SocketTransferCompletedData{
			IsSuccess: true,
			ShareID:   it.shareID,
			IsSend:    true,
			RemainCnt: remainCnt,
		},
	})); err != nil {
		return err
	}

	select {
	case peerDone := <-doneCh:
		if !peerDone.IsSuccess {
			return errors.New("transfer: peer reported transfer failure")
		}
	case <-time.After(m.cfg.BarrierTimeout):
		return errors.New("transfer: timed out waiting for peer SocketTransferCompleted")
	case <-ctx.Done():
		return ctx.Err()
	}

	m.updateProgress(uniqueID, it.shareID, it.wireName, it.size, it.size, store.FileStatusSendCompleted, it.localPath)
	return nil
}

// CancelTransfer cancels a specific shareID/folderID (or all active transfers if targetID == "").
func (m *Manager) CancelTransfer(targetID string) error {
	msg := session.FlowMessage{
		Cmd:     session.CmdShareStop,
		Result:  targetID,
		Version: session.NotificationProtocolVersion,
	}
	_ = m.cfg.SendMessage(msg)
	m.handleCancelInternal(targetID)
	return nil
}

// HandleMessage processes incoming ShareStart, ShareStop, SocketTransferStart, and SocketTransferCompleted messages.
func (m *Manager) HandleMessage(ctx context.Context, msg session.FlowMessage) {
	switch msg.Cmd {
	case session.CmdShareStart:
		if msg.Body != nil && len(msg.Body.ShareContents) > 0 {
			m.handleIncomingShareStart(ctx, msg.Body.ShareContents)
		}
	case session.CmdSocketTransferStart:
		if msg.Body != nil && msg.Body.SocketTransferStart != nil {
			st := *msg.Body.SocketTransferStart
			m.deliverStart(st)
		}
	case session.CmdSocketTransferCompleted:
		if msg.Body != nil && msg.Body.SocketTransferCompleted != nil {
			done := *msg.Body.SocketTransferCompleted
			// remainCnt == -1 is the Text/URL delivery ACK!
			if done.RemainCnt == -1 {
				status := store.FileStatusSendCompleted
				if !done.IsSuccess {
					status = store.FileStatusSendFailed
				}
				if m.cfg.Repo != nil {
					_ = m.cfg.Repo.UpdateFileStatus(done.ShareID, status, 0, "")
				}
				m.notifyUpdated("")
				return
			}
			m.deliverDone(done)
		}
	case session.CmdShareStop:
		m.handleCancelInternal(msg.Result)
	}
}

func (m *Manager) handleIncomingShareStart(ctx context.Context, list []session.ShareContentData) {
	first := list[0]
	if first.ContentType == session.ContentTypeText || first.ContentType == session.ContentTypeURL {
		for _, item := range list {
			bodyText := ""
			titleText := ""
			if item.TextInfo != nil {
				bodyText = item.TextInfo.Body
				titleText = item.TextInfo.Title
			}
			cat := store.CategoryText
			urlStr := ""
			if item.ContentType == session.ContentTypeURL || IsHTTPURL(bodyText) {
				cat = store.CategoryURL
				urlStr = strings.TrimSpace(bodyText)
			}
			nowMs := time.Now().UnixMilli()
			uid := uuidutil.NewV4()
			rec := store.NotificationRecord{
				UniqueID:           uid,
				Category:           cat,
				GroupName:          store.GroupFlowHistory,
				Tag:                fmt.Sprintf("%d", nowMs),
				Title:              titleText,
				Content:            bodyText,
				Ticks:              nowMs,
				Count:              1,
				IsRead:             false,
				IsMine:             false,
				URL:                urlStr,
				ShareID:            item.ShareID,
				FileTransferStatus: store.FileStatusReceiveCompleted,
			}
			if m.cfg.Repo != nil {
				_ = m.cfg.Repo.UpsertNotification(rec)
			}
			m.notifyUpdated(uid)

			// Send Text/URL completion ACK (remainCnt = -1)
			if m.cfg.PeerNotiVersion == nil || m.cfg.PeerNotiVersion() >= session.AckTextURLMinVersion {
				_ = m.cfg.SendMessage(session.NewMessage(session.CmdSocketTransferCompleted, &session.FlowMessageBody{
					SocketTransferCompleted: &session.SocketTransferCompletedData{
						IsSuccess: true,
						ShareID:   item.ShareID,
						IsSend:    false,
						RemainCnt: -1,
					},
				}))
			}
			if urlStr != "" && m.cfg.FetchOpenGraph {
				go m.populateOpenGraph(ctx, uid, urlStr)
			}
		}
		return
	}

	// Incoming FILE / DROP batch
	var fileItems []session.ShareContentData
	var totalSize int64
	isFolder := false
	for _, it := range list {
		if it.FileInfo == nil {
			continue
		}
		if it.ParentID != "" || strings.Contains(it.FileInfo.FileName, "/") {
			isFolder = true
		}
		totalSize += it.FileInfo.FileSize
		fileItems = append(fileItems, it)
		m.registerWaiters(it.ShareID)
	}
	if len(fileItems) == 0 {
		return
	}

	nowMs := time.Now().UnixMilli()
	uid := uuidutil.NewV4()
	baseFirst := filepath.Base(filepath.FromSlash(fileItems[0].FileInfo.FileName))
	title := baseFirst
	if len(fileItems) > 1 {
		title = fmt.Sprintf("%s and %d more", baseFirst, len(fileItems)-1)
	}
	fileRecs := make([]store.FileRecord, 0, len(fileItems))
	for _, it := range fileItems {
		safeRel := sanitizeRelativePath(it.FileInfo.FileName)
		fileRecs = append(fileRecs, store.FileRecord{
			NotificationDataID: uid,
			ShareID:            it.ShareID,
			ParentShareID:      it.ParentID,
			FileName:           filepath.Base(safeRel),
			RelativeFilePath:   safeRel,
			FileSize:           it.FileInfo.FileSize,
			FileTransferStatus: store.FileStatusWaitingToReceive,
			IVString:           it.FileInfo.IVString,
		})
	}
	rec := store.NotificationRecord{
		UniqueID:            uid,
		Category:            store.CategoryFile,
		GroupName:           store.GroupFlowHistory,
		Tag:                 fmt.Sprintf("%d", nowMs),
		Title:               title,
		Ticks:               nowMs,
		Count:               len(fileItems),
		IsRead:              false,
		IsMine:              false,
		ShareID:             fileItems[0].ShareID,
		FileSize:            totalSize,
		FileTransferStatus:  store.FileStatusWaitingToReceive,
		IsFolderTransfer:    isFolder,
		IsMultiFileTransfer: len(fileItems) > 1,
		Files:               fileRecs,
	}
	if m.cfg.Repo != nil {
		_ = m.cfg.Repo.UpsertNotification(rec)
	}
	m.notifyUpdated(uid)

	go m.runIncomingBatch(ctx, uid, fileItems)
}

func (m *Manager) runIncomingBatch(parentCtx context.Context, uniqueID string, items []session.ShareContentData) {
	m.transferMu.Lock()
	defer m.transferMu.Unlock()

	ctx, cancel := context.WithCancel(parentCtx)
	m.mu.Lock()
	m.activeStop = cancel
	m.mu.Unlock()
	defer func() {
		cancel()
		for _, it := range items {
			m.clearWaiters(it.ShareID)
		}
	}()

	dataConn, err := m.ensureTransferSockets(ctx)
	if err != nil {
		m.failIncoming(uniqueID, items)
		return
	}

	destRoot := m.incomingDir()
	_ = os.MkdirAll(destRoot, 0o755)

	for idx, it := range items {
		remainCnt := len(items) - 1 - idx
		if err := m.receiveSingleFile(ctx, dataConn, uniqueID, destRoot, it, remainCnt); err != nil {
			m.failIncoming(uniqueID, items[idx:])
			m.mu.Lock()
			m.closeSocketsLocked()
			m.mu.Unlock()
			return
		}
	}

	m.mu.Lock()
	m.closeSocketsLocked()
	m.mu.Unlock()
}

func (m *Manager) receiveSingleFile(ctx context.Context, conn net.Conn, uniqueID, destRoot string, it session.ShareContentData, remainCnt int) error {
	startCh, doneCh := m.getWaiters(it.ShareID)

	// Wait for sender's RecvSocketTransferStartCommand
	select {
	case <-startCh:
	case <-time.After(m.cfg.BarrierTimeout):
		return errors.New("transfer: timed out waiting for sender SocketTransferStart")
	case <-ctx.Done():
		return ctx.Err()
	}

	safeRel := sanitizeRelativePath(it.FileInfo.FileName)
	targetPath := uniqueDestinationPath(filepath.Join(destRoot, safeRel))
	partPath := filepath.Join(destRoot, fmt.Sprintf(".%s.%s.part", filepath.Base(safeRel), it.ShareID))
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return err
	}

	var offset int64
	if st, sErr := os.Stat(partPath); sErr == nil && st.Size() > 0 && st.Size() < it.FileInfo.FileSize {
		offset = st.Size()
	}

	// Reply with RecvSocketTransferStartCommand carrying resume offset
	if err := m.cfg.SendMessage(session.NewMessage(session.CmdSocketTransferStart, &session.FlowMessageBody{
		SocketTransferStart: &session.SocketTransferStartData{
			ShareID:   it.ShareID,
			Offset:    offset,
			RemainCnt: remainCnt,
		},
	})); err != nil {
		return err
	}

	openFlags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		openFlags |= os.O_APPEND
	} else {
		openFlags |= os.O_TRUNC
	}
	outFile, err := os.OpenFile(partPath, openFlags, 0o644)
	if err != nil {
		return err
	}

	key := m.cfg.SessionKey()
	ctr, err := crypto.NewAesCtrCipherDynamic(key[:], it.FileInfo.IVString, m.isDynamicIV())
	if err != nil {
		_ = outFile.Close()
		return err
	}
	stream := ctr.NewStream()

	m.updateProgress(uniqueID, it.ShareID, safeRel, offset, it.FileInfo.FileSize, store.FileStatusReceiving, "")

	buf := make([]byte, ChunkBufferSize)
	received := offset
	for received < it.FileInfo.FileSize {
		if ctx.Err() != nil {
			_ = outFile.Close()
			return ctx.Err()
		}
		want := int64(len(buf))
		if rem := it.FileInfo.FileSize - received; rem < want {
			want = rem
		}
		n, rErr := conn.Read(buf[:want])
		if n > 0 {
			stream.XORKeyStream(buf[:n], buf[:n])
			if _, wErr := outFile.Write(buf[:n]); wErr != nil {
				_ = outFile.Close()
				return wErr
			}
			received += int64(n)
			m.updateProgress(uniqueID, it.ShareID, safeRel, received, it.FileInfo.FileSize, store.FileStatusReceiving, "")
		}
		if rErr != nil {
			_ = outFile.Close()
			return rErr
		}
	}
	if err := outFile.Sync(); err != nil {
		_ = outFile.Close()
		return err
	}
	_ = outFile.Close()

	if err := os.Rename(partPath, targetPath); err != nil {
		return err
	}

	// Send receiver's RecvSocketTransferCompletedCommand(isSend=false) and wait for sender's completion
	if err := m.cfg.SendMessage(session.NewMessage(session.CmdSocketTransferCompleted, &session.FlowMessageBody{
		SocketTransferCompleted: &session.SocketTransferCompletedData{
			IsSuccess: true,
			ShareID:   it.ShareID,
			IsSend:    false,
			RemainCnt: remainCnt,
		},
	})); err != nil {
		return err
	}

	select {
	case peerDone := <-doneCh:
		if !peerDone.IsSuccess {
			return errors.New("transfer: sender reported failure")
		}
	case <-time.After(m.cfg.BarrierTimeout):
		return errors.New("transfer: timed out waiting for sender SocketTransferCompleted")
	case <-ctx.Done():
		return ctx.Err()
	}

	m.updateProgress(uniqueID, it.ShareID, safeRel, it.FileInfo.FileSize, it.FileInfo.FileSize, store.FileStatusReceiveCompleted, targetPath)
	return nil
}

func (m *Manager) ensureTransferSockets(ctx context.Context) (net.Conn, error) {
	m.mu.Lock()
	if m.dataConn != nil && m.checkConn != nil {
		c := m.dataConn
		m.mu.Unlock()
		return c, nil
	}
	m.closeSocketsLocked()
	m.mu.Unlock()

	bindIP := m.localIP()
	// Socket 1: FILE_SHARE
	ln1, err := net.Listen("tcp4", net.JoinHostPort(bindIP, "0"))
	if err != nil {
		return nil, err
	}
	defer ln1.Close()
	port1 := ln1.Addr().(*net.TCPAddr).Port

	if err := m.cfg.SendMessage(session.NewMessage(session.CmdSocketServerOpened, &session.FlowMessageBody{
		SocketServerInfo: &session.SocketServerInfoData{
			Type:    session.SocketTypeFileShare,
			Address: bindIP,
			Port:    port1,
		},
	})); err != nil {
		return nil, err
	}

	dataConn, err := acceptWithTimeout(ctx, ln1, m.cfg.AcceptTimeout)
	if err != nil {
		return nil, fmt.Errorf("transfer: accept FILE_SHARE: %w", err)
	}

	// Socket 2: FILE_SHARE_CONNECTION_CHECK
	ln2, err := net.Listen("tcp4", net.JoinHostPort(bindIP, "0"))
	if err != nil {
		_ = dataConn.Close()
		return nil, err
	}
	defer ln2.Close()
	port2 := ln2.Addr().(*net.TCPAddr).Port

	if err := m.cfg.SendMessage(session.NewMessage(session.CmdSocketServerOpened, &session.FlowMessageBody{
		SocketServerInfo: &session.SocketServerInfoData{
			Type:    session.SocketTypeFileShareCheck,
			Address: bindIP,
			Port:    port2,
		},
	})); err != nil {
		_ = dataConn.Close()
		return nil, err
	}

	checkConn, err := acceptWithTimeout(ctx, ln2, m.cfg.AcceptTimeout)
	if err != nil {
		_ = dataConn.Close()
		return nil, fmt.Errorf("transfer: accept FILE_SHARE_CONNECTION_CHECK: %w", err)
	}

	m.mu.Lock()
	m.dataConn = dataConn
	m.checkConn = checkConn
	m.mu.Unlock()

	// Monitor checkConn for abrupt peer death mid-transfer
	go func(cc net.Conn, dc net.Conn) {
		var b [4]byte
		_, _ = cc.Read(b[:])
		m.mu.Lock()
		if m.checkConn == cc {
			_ = dc.Close()
		}
		m.mu.Unlock()
	}(checkConn, dataConn)

	return dataConn, nil
}

func acceptWithTimeout(ctx context.Context, ln net.Listener, timeout time.Duration) (net.Conn, error) {
	if tcpLn, ok := ln.(*net.TCPListener); ok {
		_ = tcpLn.SetDeadline(time.Now().Add(timeout))
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-done:
		}
	}()
	return ln.Accept()
}

func (m *Manager) registerWaiters(shareID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.startWaiter[shareID]; !ok {
		m.startWaiter[shareID] = make(chan session.SocketTransferStartData, 1)
	}
	if _, ok := m.doneWaiter[shareID]; !ok {
		m.doneWaiter[shareID] = make(chan session.SocketTransferCompletedData, 1)
	}
}

func (m *Manager) getWaiters(shareID string) (chan session.SocketTransferStartData, chan session.SocketTransferCompletedData) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureWaiterLocked(shareID)
	return m.startWaiter[shareID], m.doneWaiter[shareID]
}

func (m *Manager) ensureWaiterLocked(shareID string) {
	if _, ok := m.startWaiter[shareID]; !ok {
		m.startWaiter[shareID] = make(chan session.SocketTransferStartData, 1)
	}
	if _, ok := m.doneWaiter[shareID]; !ok {
		m.doneWaiter[shareID] = make(chan session.SocketTransferCompletedData, 1)
	}
}

func (m *Manager) deliverStart(st session.SocketTransferStartData) {
	m.mu.Lock()
	m.ensureWaiterLocked(st.ShareID)
	ch := m.startWaiter[st.ShareID]
	m.mu.Unlock()
	select {
	case ch <- st:
	default:
	}
}

func (m *Manager) deliverDone(done session.SocketTransferCompletedData) {
	m.mu.Lock()
	m.ensureWaiterLocked(done.ShareID)
	ch := m.doneWaiter[done.ShareID]
	m.mu.Unlock()
	select {
	case ch <- done:
	default:
	}
}

func (m *Manager) clearWaiters(shareID string) {
	m.mu.Lock()
	delete(m.startWaiter, shareID)
	delete(m.doneWaiter, shareID)
	m.mu.Unlock()
}

func (m *Manager) handleCancelInternal(targetID string) {
	m.mu.Lock()
	if m.activeStop != nil {
		m.activeStop()
		m.activeStop = nil
	}
	m.closeSocketsLocked()
	m.mu.Unlock()

	if targetID != "" && m.cfg.Repo != nil {
		_ = m.cfg.Repo.UpdateFileStatus(targetID, store.FileStatusSendCanceled, 0, "")
	}
	m.notifyUpdated("")
}

func (m *Manager) failOutgoing(uniqueID string, rem []preparedOutFile) {
	for _, it := range rem {
		m.updateProgress(uniqueID, it.shareID, it.wireName, 0, it.size, store.FileStatusSendFailed, it.localPath)
	}
}

func (m *Manager) failIncoming(uniqueID string, rem []session.ShareContentData) {
	for _, it := range rem {
		var sz int64
		var name string
		if it.FileInfo != nil {
			sz = it.FileInfo.FileSize
			name = it.FileInfo.FileName
		}
		m.updateProgress(uniqueID, it.ShareID, name, 0, sz, store.FileStatusReceiveFailed, "")
	}
}

func (m *Manager) updateProgress(uniqueID, shareID, fileName string, completed, total int64, status store.FileShareStatus, localPath string) {
	if m.cfg.Repo != nil {
		_ = m.cfg.Repo.UpdateFileStatus(shareID, status, completed, localPath)
	}
	if m.cfg.OnProgress != nil {
		m.cfg.OnProgress(ProgressEvent{
			UniqueID:       uniqueID,
			ShareID:        shareID,
			FileName:       fileName,
			CompletedBytes: completed,
			TotalBytes:     total,
			Status:         status,
		})
	}
	m.notifyUpdated(uniqueID)
}

func (m *Manager) notifyUpdated(uniqueID string) {
	if m.cfg.OnRecordUpdated != nil {
		m.cfg.OnRecordUpdated(uniqueID)
	}
}

func (m *Manager) isDynamicIV() bool {
	if m.cfg.IsDynamicIVAllowed != nil {
		return m.cfg.IsDynamicIVAllowed()
	}
	return true
}

func (m *Manager) localIP() string {
	if m.cfg.LocalBindIP != nil {
		if ip := m.cfg.LocalBindIP(); ip != "" {
			return ip
		}
	}
	return "127.0.0.1"
}

func (m *Manager) incomingDir() string {
	if m.cfg.IncomingFolder != nil {
		if d := m.cfg.IncomingFolder(); d != "" {
			return d
		}
	}
	return store.DefaultIncomingFolder()
}

// sanitizeRelativePath converts forward-slash wire paths into safe relative paths free of '..' or leading '/'.
func sanitizeRelativePath(wireName string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(wireName), "\\", "/")
	var cleanParts []string
	for _, p := range strings.Split(normalized, "/") {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == ".." {
			continue
		}
		cleanParts = append(cleanParts, p)
	}
	if len(cleanParts) == 0 {
		return "received_file"
	}
	return filepath.Join(cleanParts...)
}

func uniqueDestinationPath(dest string) string {
	if _, err := os.Stat(dest); errors.Is(err, os.ErrNotExist) {
		return dest
	}
	ext := filepath.Ext(dest)
	stem := strings.TrimSuffix(dest, ext)
	for i := 1; i < 10000; i++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
	return fmt.Sprintf("%s_%d%s", stem, time.Now().UnixNano(), ext)
}

var (
	ogTitleRe = regexp.MustCompile(`(?is)<meta[^>]+property=["']og:title["'][^>]+content=["']([^"']+)["']`)
	ogDescRe  = regexp.MustCompile(`(?is)<meta[^>]+property=["']og:description["'][^>]+content=["']([^"']+)["']`)
	htmlTitRe = regexp.MustCompile(`(?is)<title[^>]*>([^<]+)</title>`)
)

func (m *Manager) populateOpenGraph(ctx context.Context, uniqueID, urlStr string) {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return
	}
	page := string(raw)
	title := ""
	if sub := ogTitleRe.FindStringSubmatch(page); len(sub) == 2 {
		title = html.UnescapeString(strings.TrimSpace(sub[1]))
	} else if sub := htmlTitRe.FindStringSubmatch(page); len(sub) == 2 {
		title = html.UnescapeString(strings.TrimSpace(sub[1]))
	}
	desc := ""
	if sub := ogDescRe.FindStringSubmatch(page); len(sub) == 2 {
		desc = html.UnescapeString(strings.TrimSpace(sub[1]))
	}
	if title != "" && m.cfg.Repo != nil {
		_ = m.cfg.Repo.UpdateOGMetadata(uniqueID, title, desc, urlStr)
		m.notifyUpdated(uniqueID)
	}
}
