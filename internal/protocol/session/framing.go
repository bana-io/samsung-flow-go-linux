package session

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
)

const (
	HeaderSize              = 10
	FixedTypeValue   uint16 = 0x0001
	MaxPacketLength         = 64 * 1024 * 1024 // 64 MiB safety cap for single JSON control frame
	AESCBCMinAuthVer        = 13
)

var (
	KeepAliveSendBytes = [2]byte{0xFF, 0xFE}
	KeepAliveRecvBytes = [2]byte{0xFF, 0xFD}

	ErrCorruptFrameHeader = errors.New("session: corrupt 10-byte frame header")
	ErrDecryptionFailed   = errors.New("session: failed to decrypt FlowMessage frame")
)

// NewFlowMessageCipher constructs the appropriate session channel cipher for targetAuthVersion:
//   - AES-128-CBC/PKCS7 when targetAuthVersion >= 13 (modern phones)
//   - AES-128-CTR/NoPadding when targetAuthVersion < 13 (legacy phones)
func NewFlowMessageCipher(sessionKey [32]byte, targetAuthVersion int) (crypto.SessionCipher, error) {
	if targetAuthVersion == 0 || targetAuthVersion >= AESCBCMinAuthVer {
		return crypto.NewAesCbcCipher(sessionKey[:])
	}
	return crypto.NewAesCtrCipher(sessionKey[:])
}

// EncodeFlowMessage encrypts msg as UTF-8 JSON and prepends Samsung Flow's 10-byte Big-Endian header:
//
//	u32be TotalLen (10 + len(ciphertext)) | u16be 0x0001 | u32be CiphertextLen | Ciphertext
func EncodeFlowMessage(ciph crypto.SessionCipher, msg FlowMessage) ([]byte, error) {
	if msg.Version == 0 {
		msg.Version = NotificationProtocolVersion
	}
	plain, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	ciphertext, err := ciph.Encrypt(plain)
	if err != nil {
		return nil, err
	}
	totalLen := HeaderSize + len(ciphertext)
	out := make([]byte, totalLen)
	binary.BigEndian.PutUint32(out[0:4], uint32(totalLen))
	binary.BigEndian.PutUint16(out[4:6], FixedTypeValue)
	binary.BigEndian.PutUint32(out[6:10], uint32(len(ciphertext)))
	copy(out[10:], ciphertext)
	return out, nil
}

// StripKeepAliveChunk removes up to two leading and up to two trailing 2-byte keepalive sentinels
// (0xFF 0xFD or 0xFF 0xFE) from a raw socket read chunk, matching ConnectionBase.RemoveKeepAlivePacket.
func StripKeepAliveChunk(chunk []byte) (cleaned []byte, sawKeepAlive bool) {
	s := chunk
	for i := 0; i < 2 && len(s) >= 2; i++ {
		if isKeepAlivePair(s[0], s[1]) {
			s = s[2:]
			sawKeepAlive = true
		} else {
			break
		}
	}
	for i := 0; i < 2 && len(s) >= 2; i++ {
		n := len(s)
		if isKeepAlivePair(s[n-2], s[n-1]) {
			s = s[:n-2]
			sawKeepAlive = true
		} else {
			break
		}
	}
	return s, sawKeepAlive
}

func isKeepAlivePair(b0, b1 byte) bool {
	return b0 == 0xFF && (b1 == 0xFD || b1 == 0xFE)
}

// FrameReassembler buffers arbitrary TCP/RFCOMM read chunks, strips keepalive sentinels,
// and extracts complete decrypted FlowMessage frames.
type FrameReassembler struct {
	ciph crypto.SessionCipher
	buf  []byte
}

// NewFrameReassembler creates a stateful reassembler using ciph.
func NewFrameReassembler(ciph crypto.SessionCipher) *FrameReassembler {
	return &FrameReassembler{ciph: ciph}
}

// Push appends raw bytes read from the socket and returns zero or more decoded FlowMessages.
func (fr *FrameReassembler) Push(rawChunk []byte) ([]FlowMessage, error) {
	cleaned, _ := StripKeepAliveChunk(rawChunk)
	if len(cleaned) == 0 {
		return nil, nil
	}
	fr.buf = append(fr.buf, cleaned...)

	var out []FlowMessage
	for {
		// Also strip any keepalive sentinels sitting directly at a frame boundary between coalesced frames.
		for len(fr.buf) >= 2 && isKeepAlivePair(fr.buf[0], fr.buf[1]) {
			fr.buf = fr.buf[2:]
		}
		if len(fr.buf) < HeaderSize {
			break
		}
		totalLen := int(binary.BigEndian.Uint32(fr.buf[0:4]))
		fixedType := binary.BigEndian.Uint16(fr.buf[4:6])
		cipherLen := int(binary.BigEndian.Uint32(fr.buf[6:10]))

		if fixedType != FixedTypeValue || totalLen <= HeaderSize+1 || totalLen > MaxPacketLength || cipherLen != totalLen-HeaderSize {
			return out, fmt.Errorf("%w: total=%d type=0x%04x cipher=%d", ErrCorruptFrameHeader, totalLen, fixedType, cipherLen)
		}
		if len(fr.buf) < totalLen {
			break
		}

		ciphertext := fr.buf[HeaderSize:totalLen]
		plain, err := fr.ciph.Decrypt(ciphertext)
		if err != nil {
			return out, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
		}
		// Advance buffer (compact when empty to avoid unbounded growth)
		if len(fr.buf) == totalLen {
			fr.buf = fr.buf[:0]
		} else {
			fr.buf = append(fr.buf[:0], fr.buf[totalLen:]...)
		}

		var msg FlowMessage
		if err := json.Unmarshal(plain, &msg); err != nil {
			return out, fmt.Errorf("session: invalid FlowMessage JSON: %w", err)
		}
		out = append(out, msg)
	}
	return out, nil
}
