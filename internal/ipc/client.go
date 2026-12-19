package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Client communicates with samsung-flowd over its Unix domain socket.
type Client struct {
	socketPath string
	mu         sync.Mutex
	conn       net.Conn
	reader     *bufio.Scanner
	nextID     atomic.Uint64
}

// Dial connects an RPC Client to socketPath.
func Dial(socketPath string) (*Client, error) {
	conn, err := net.DialTimeout("unix", socketPath, 3*time.Second)
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 32*1024*1024)
	return &Client{
		socketPath: socketPath,
		conn:       conn,
		reader:     sc,
	}, nil
}

// Close closes the RPC socket connection.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		err := c.conn.Close()
		c.conn = nil
		return err
	}
	return nil
}

// Call invokes method on samsung-flowd and decodes the response into dst (if non-nil).
func (c *Client) Call(ctx context.Context, method string, params any, dst any) error {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}

	id := c.nextID.Add(1)
	req := Request{ID: id, Method: method, Params: rawParams}
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return errors.New("ipc: client closed")
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = c.conn.SetDeadline(dl)
	} else {
		_ = c.conn.SetDeadline(time.Now().Add(65 * time.Second))
	}
	defer func() { _ = c.conn.SetDeadline(time.Time{}) }()

	if _, err := c.conn.Write(line); err != nil {
		return err
	}
	if !c.reader.Scan() {
		if err := c.reader.Err(); err != nil {
			return err
		}
		return errors.New("ipc: daemon closed connection")
	}

	var resp Response
	if err := json.Unmarshal(c.reader.Bytes(), &resp); err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	if dst != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, dst)
	}
	return nil
}

// Subscribe opens a dedicated event-streaming connection to socketPath and calls onEvent until ctx is canceled or disconnected.
func Subscribe(ctx context.Context, socketPath string, onEvent func(Event)) error {
	conn, err := net.DialTimeout("unix", socketPath, 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	subReq, _ := json.Marshal(Request{ID: 1, Method: MethodSubscribe})
	subReq = append(subReq, '\n')
	if _, err := conn.Write(subReq); err != nil {
		return err
	}

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 32*1024*1024)

	// Read initial OK response
	if !sc.Scan() {
		return errors.New("ipc: subscribe handshake failed")
	}

	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err == nil && ev.Event != "" {
			if onEvent != nil {
				onEvent(ev)
			}
		}
	}
	return sc.Err()
}
