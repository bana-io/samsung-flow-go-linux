package crypto

import (
	"bytes"
	"errors"
	"fmt"
)

const AESBlockSize = 16

var (
	ErrInvalidBlockSize = errors.New("crypto: invalid AES block size")
	ErrInvalidPadding   = errors.New("crypto: invalid PKCS#7 padding")
)

// PKCS7Pad pads data to a multiple of blockSize using PKCS#7 (equivalent to PKCS#5 for 16-byte blocks in Java/BouncyCastle).
func PKCS7Pad(data []byte, blockSize int) ([]byte, error) {
	if blockSize <= 0 || blockSize > 255 {
		return nil, ErrInvalidBlockSize
	}
	padLen := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+padLen)
	copy(out, data)
	copy(out[len(data):], bytes.Repeat([]byte{byte(padLen)}, padLen))
	return out, nil
}

// PKCS7Unpad validates and removes PKCS#7 padding in constant-style loop over the padding suffix.
func PKCS7Unpad(data []byte, blockSize int) ([]byte, error) {
	if blockSize <= 0 || blockSize > 255 {
		return nil, ErrInvalidBlockSize
	}
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, fmt.Errorf("%w: ciphertext length %d not a multiple of %d", ErrInvalidPadding, len(data), blockSize)
	}
	padLen := int(data[len(data)-1])
	if padLen == 0 || padLen > blockSize || padLen > len(data) {
		return nil, ErrInvalidPadding
	}
	var bad byte
	for i := len(data) - padLen; i < len(data); i++ {
		bad |= data[i] ^ byte(padLen)
	}
	if bad != 0 {
		return nil, ErrInvalidPadding
	}
	out := make([]byte, len(data)-padLen)
	copy(out, data[:len(data)-padLen])
	return out, nil
}
