//go:build linux

package bluetooth

/*
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdint.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

#ifndef AF_BLUETOOTH
#define AF_BLUETOOTH 31
#endif

#ifndef BTPROTO_RFCOMM
#define BTPROTO_RFCOMM 3
#endif

typedef struct {
	uint8_t b[6];
} __attribute__((packed)) sf_bdaddr_t;

typedef struct {
	sa_family_t rc_family;
	sf_bdaddr_t rc_bdaddr;
	uint8_t     rc_channel;
} sf_sockaddr_rc;

static int sf_rfcomm_connect(const uint8_t bdaddr_le[6], uint8_t channel, int timeout_ms, int *out_errno) {
	int fd = socket(AF_BLUETOOTH, SOCK_STREAM | SOCK_CLOEXEC | SOCK_NONBLOCK, BTPROTO_RFCOMM);
	if (fd < 0) {
		*out_errno = errno;
		return -1;
	}
	sf_sockaddr_rc addr;
	memset(&addr, 0, sizeof(addr));
	addr.rc_family = AF_BLUETOOTH;
	memcpy(addr.rc_bdaddr.b, bdaddr_le, 6);
	addr.rc_channel = channel;

	int rc = connect(fd, (struct sockaddr *)&addr, sizeof(addr));
	if (rc == 0) {
		return fd;
	}
	if (errno != EINPROGRESS && errno != EAGAIN) {
		*out_errno = errno;
		close(fd);
		return -1;
	}

	struct pollfd pfd;
	pfd.fd = fd;
	pfd.events = POLLOUT;
	pfd.revents = 0;
	int prc = poll(&pfd, 1, timeout_ms);
	if (prc <= 0) {
		*out_errno = (prc == 0) ? ETIMEDOUT : errno;
		close(fd);
		return -1;
	}
	int so_err = 0;
	socklen_t len = sizeof(so_err);
	if (getsockopt(fd, SOL_SOCKET, SO_ERROR, &so_err, &len) < 0) {
		*out_errno = errno;
		close(fd);
		return -1;
	}
	if (so_err != 0) {
		*out_errno = so_err;
		close(fd);
		return -1;
	}
	return fd;
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Samsung Flow Bluetooth RFCOMM Service UUIDs.
const (
	UUIDAuthPCTrigger    = "BD3C76F3-8572-4687-B392-0FE5BDEFE643"
	UUIDAuthPhoneTrigger = "2C6A4FD9-C020-485D-9910-78A28D885932"
	UUIDNotification     = "B0D85563-4A77-495A-AF8D-87FB0FDA9FCF"
)

// ParseBDAddrLittleEndian parses "AA:BB:CC:DD:EE:FF" into BlueZ's reversed 6-byte little-endian bdaddr_t ([FF,EE,DD,CC,BB,AA]).
func ParseBDAddrLittleEndian(mac string) ([6]byte, error) {
	var out [6]byte
	parts := strings.Split(strings.TrimSpace(mac), ":")
	if len(parts) != 6 {
		return out, fmt.Errorf("bluetooth: invalid MAC address %q", mac)
	}
	for i := 0; i < 6; i++ {
		b, err := strconv.ParseUint(parts[i], 16, 8)
		if err != nil {
			return out, fmt.Errorf("bluetooth: invalid hex byte %q in %q", parts[i], mac)
		}
		out[5-i] = byte(b)
	}
	return out, nil
}

type rfcommAddr struct {
	mac     string
	channel uint8
}

func (a rfcommAddr) Network() string { return "rfcomm" }
func (a rfcommAddr) String() string  { return fmt.Sprintf("%s#%d", a.mac, a.channel) }

// rfcommConn wraps a non-blocking AF_BLUETOOTH BTPROTO_RFCOMM *os.File as a full net.Conn.
type rfcommConn struct {
	file   *os.File
	local  rfcommAddr
	remote rfcommAddr
}

func (c *rfcommConn) Read(b []byte) (int, error)         { return c.file.Read(b) }
func (c *rfcommConn) Write(b []byte) (int, error)        { return c.file.Write(b) }
func (c *rfcommConn) Close() error                       { return c.file.Close() }
func (c *rfcommConn) LocalAddr() net.Addr                { return c.local }
func (c *rfcommConn) RemoteAddr() net.Addr               { return c.remote }
func (c *rfcommConn) SetDeadline(t time.Time) error      { return c.file.SetDeadline(t) }
func (c *rfcommConn) SetReadDeadline(t time.Time) error  { return c.file.SetReadDeadline(t) }
func (c *rfcommConn) SetWriteDeadline(t time.Time) error { return c.file.SetWriteDeadline(t) }

// DialRFCOMM connects to a remote Bluetooth device MAC and RFCOMM channel (1..30) using Linux AF_BLUETOOTH sockets.
func DialRFCOMM(ctx context.Context, remoteMAC string, channel uint8, timeout time.Duration) (net.Conn, error) {
	if channel == 0 || channel > 30 {
		return nil, errors.New("bluetooth: RFCOMM channel must be between 1 and 30")
	}
	bdLE, err := ParseBDAddrLittleEndian(remoteMAC)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 && rem < timeout {
			timeout = rem
		}
	}
	ms := int(timeout.Milliseconds())
	if ms <= 0 {
		ms = 1000
	}

	var cErrno C.int
	fd := C.sf_rfcomm_connect((*C.uint8_t)(unsafe.Pointer(&bdLE[0])), C.uint8_t(channel), C.int(ms), &cErrno)
	if fd < 0 {
		return nil, fmt.Errorf("bluetooth: rfcomm connect %s ch %d: %w", remoteMAC, channel, syscall.Errno(cErrno))
	}
	f := os.NewFile(uintptr(fd), fmt.Sprintf("rfcomm:%s:%d", remoteMAC, channel))
	if f == nil {
		C.close(fd)
		return nil, errors.New("bluetooth: failed to wrap RFCOMM fd")
	}
	return &rfcommConn{
		file:   f,
		local:  rfcommAddr{mac: "00:00:00:00:00:00", channel: 0},
		remote: rfcommAddr{mac: strings.ToUpper(remoteMAC), channel: channel},
	}, nil
}
