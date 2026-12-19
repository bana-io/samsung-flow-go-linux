package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var ErrDaemonAlreadyRunning = errors.New("ipc: another samsung-flowd instance is already listening on socket")

// Handler processes incoming RPC requests from IPC clients.
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Server hosts the Unix domain socket RPC and event-broadcast endpoint for samsung-flowd.
type Server struct {
	socketPath string
	handler    Handler
	ln         net.Listener

	mu          sync.Mutex
	subscribers map[*subscriber]struct{}
	closed      bool
}

type subscriber struct {
	conn net.Conn
	ch   chan []byte
}

// Listen binds socketPath with 0600 permissions after checking for an active existing daemon.
func Listen(socketPath string, handler Handler) (*Server, error) {
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Stat(socketPath); err == nil {
		// Probe if an existing daemon is alive
		probe, dErr := net.DialTimeout("unix", socketPath, 400*time.Millisecond)
		if dErr == nil {
			_ = probe.Close()
			return nil, fmt.Errorf("%w: %s", ErrDaemonAlreadyRunning, socketPath)
		}
		_ = os.Remove(socketPath)
	}

	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(socketPath, 0o600)

	return &Server{
		socketPath:  socketPath,
		handler:     handler,
		ln:          ln,
		subscribers: make(map[*subscriber]struct{}),
	}, nil
}

// Serve accepts client connections until ctx is canceled or Close is called.
func (s *Server) Serve(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		_ = s.Close()
	}()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed || ctx.Err() != nil {
				return nil
			}
			continue
		}
		go s.handleConn(ctx, conn)
	}
}

// Broadcast serializes payload into an Event line and fans it out non-blockingly to all subscribed UI clients.
func (s *Server) Broadcast(eventType string, payload any) {
	var rawPayload json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err == nil {
			rawPayload = b
		}
	}
	line, err := json.Marshal(Event{Event: eventType, Payload: rawPayload})
	if err != nil {
		return
	}
	line = append(line, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	for sub := range s.subscribers {
		select {
		case sub.ch <- line:
		default:
		}
	}
}

// Close closes the Unix listener, disconnects all subscribers, and unlinks socketPath.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	for sub := range s.subscribers {
		_ = sub.conn.Close()
		delete(s.subscribers, sub)
	}
	s.mu.Unlock()

	err := s.ln.Close()
	_ = os.Remove(s.socketPath)
	return err
}

func (s *Server) handleConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), 32*1024*1024)

	for scanner.Scan() {
		var req Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			_ = writeJSONLine(conn, Response{OK: false, Error: "invalid request JSON"})
			continue
		}

		if req.Method == MethodSubscribe {
			_ = writeJSONLine(conn, Response{ID: req.ID, OK: true})
			sub := &subscriber{
				conn: conn,
				ch:   make(chan []byte, 128),
			}
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				return
			}
			s.subscribers[sub] = struct{}{}
			s.mu.Unlock()

			defer func() {
				s.mu.Lock()
				delete(s.subscribers, sub)
				s.mu.Unlock()
			}()

			// Also watch for client EOF in background
			eofCh := make(chan struct{})
			go func() {
				var b [1]byte
				_, _ = conn.Read(b[:])
				close(eofCh)
			}()

			for {
				select {
				case <-ctx.Done():
					return
				case <-eofCh:
					return
				case msg := <-sub.ch:
					_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
					if _, err := conn.Write(msg); err != nil {
						return
					}
				}
			}
		}

		resVal, hErr := s.handler(ctx, req.Method, req.Params)
		if hErr != nil {
			_ = writeJSONLine(conn, Response{ID: req.ID, OK: false, Error: hErr.Error()})
			continue
		}
		var rawRes json.RawMessage
		if resVal != nil {
			b, mErr := json.Marshal(resVal)
			if mErr != nil {
				_ = writeJSONLine(conn, Response{ID: req.ID, OK: false, Error: mErr.Error()})
				continue
			}
			rawRes = b
		}
		_ = writeJSONLine(conn, Response{ID: req.ID, OK: true, Result: rawRes})
	}
}

func writeJSONLine(conn net.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = conn.Write(b)
	return err
}
