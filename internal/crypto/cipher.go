package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
)

const (
	SessionKeySourceSize = 32
	AES128KeySize        = 16
	DefaultIVSize        = 16
)

var (
	ErrInvalidKeySource = errors.New("crypto: session key source must be 32 bytes (16B key + 16B IV)")
	ErrInvalidIV        = errors.New("crypto: AES IV must be 16 bytes")
	ErrEmptyData        = errors.New("crypto: empty data")
)

// SessionCipher encrypts and decrypts discrete messages on the Samsung Flow session channel.
type SessionCipher interface {
	Encrypt(plain []byte) ([]byte, error)
	Decrypt(ciphertext []byte) ([]byte, error)
}

// SplitKeySource splits a 32-byte Samsung Flow sessionKey into a 16-byte AES-128 key and 16-byte IV,
// matching SessionCipher.GetKeyIvFromKeySource in Samsung.SamsungFlow.Security.dll.
func SplitKeySource(keySource []byte) (key, iv []byte, err error) {
	if len(keySource) != SessionKeySourceSize {
		return nil, nil, fmt.Errorf("%w: got %d bytes", ErrInvalidKeySource, len(keySource))
	}
	key = make([]byte, AES128KeySize)
	iv = make([]byte, DefaultIVSize)
	copy(key, keySource[:AES128KeySize])
	copy(iv, keySource[AES128KeySize:])
	return key, iv, nil
}

// AesCbcCipher implements Samsung Flow's AesCbcPkcs5PaddingCipher (AES-128-CBC/PKCS7),
// resetting the IV to the initial 16-byte IV for each discrete message (BouncyCastle DoFinal semantics).
type AesCbcCipher struct {
	encMu sync.Mutex
	decMu sync.Mutex
	block cipher.Block
	iv    [DefaultIVSize]byte
}

// NewAesCbcCipher creates an AES-128-CBC/PKCS7 cipher from a 32-byte keySource (keySource[0:16]=key, keySource[16:32]=IV).
func NewAesCbcCipher(keySource []byte) (*AesCbcCipher, error) {
	key, iv, err := SplitKeySource(keySource)
	if err != nil {
		return nil, err
	}
	return NewAesCbcCipherWithKeyIV(key, iv)
}

// NewAesCbcCipherWithKeyIV creates an AES-128-CBC/PKCS7 cipher from explicit 16-byte key and IV slices.
func NewAesCbcCipherWithKeyIV(key, iv []byte) (*AesCbcCipher, error) {
	if len(key) != AES128KeySize {
		return nil, fmt.Errorf("crypto: AES-128 key must be 16 bytes, got %d", len(key))
	}
	if len(iv) != DefaultIVSize {
		return nil, fmt.Errorf("%w: got %d", ErrInvalidIV, len(iv))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	c := &AesCbcCipher{block: block}
	copy(c.iv[:], iv)
	return c, nil
}

// Encrypt pads plain with PKCS#7 and encrypts it with AES-128-CBC using the configured IV.
func (c *AesCbcCipher) Encrypt(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, ErrEmptyData
	}
	c.encMu.Lock()
	defer c.encMu.Unlock()

	padded, err := PKCS7Pad(plain, AESBlockSize)
	if err != nil {
		return nil, err
	}
	ivCopy := c.iv
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(c.block, ivCopy[:]).CryptBlocks(out, padded)
	return out, nil
}

// Decrypt decrypts ciphertext with AES-128-CBC using the configured IV and strips PKCS#7 padding.
func (c *AesCbcCipher) Decrypt(ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 {
		return nil, ErrEmptyData
	}
	c.decMu.Lock()
	defer c.decMu.Unlock()

	if len(ciphertext)%AESBlockSize != 0 {
		return nil, fmt.Errorf("%w: length %d", ErrInvalidPadding, len(ciphertext))
	}
	ivCopy := c.iv
	buf := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(c.block, ivCopy[:]).CryptBlocks(buf, ciphertext)
	return PKCS7Unpad(buf, AESBlockSize)
}

// AesCtrCipher implements Samsung Flow's AesCtrNoPaddingCipher (AES-128-CTR/NoPadding)
// for both discrete legacy messages and streaming socket transfers (FileShare & Clipboard).
type AesCtrCipher struct {
	encMu sync.Mutex
	decMu sync.Mutex
	block cipher.Block
	iv    [DefaultIVSize]byte
}

// NewAesCtrCipher creates an AES-128-CTR cipher from a 32-byte keySource using keySource[16:32] as the IV.
func NewAesCtrCipher(keySource []byte) (*AesCtrCipher, error) {
	key, iv, err := SplitKeySource(keySource)
	if err != nil {
		return nil, err
	}
	return NewAesCtrCipherWithKeyIV(key, iv)
}

// NewAesCtrCipherDynamic creates an AES-128-CTR cipher matching AesCtrNoPaddingCipher.Create(sessionKey, ivString, isDynamicIvAllowed).
// When dynamicAllowed is true and ivString is non-empty, ivString is Base64-decoded as the 16-byte IV; otherwise keySource[16:32] is used.
func NewAesCtrCipherDynamic(keySource []byte, ivString string, dynamicAllowed bool) (*AesCtrCipher, error) {
	key, legacyIV, err := SplitKeySource(keySource)
	if err != nil {
		return nil, err
	}
	if !dynamicAllowed || strings.TrimSpace(ivString) == "" {
		return NewAesCtrCipherWithKeyIV(key, legacyIV)
	}
	iv, err := DecodeIVString(ivString)
	if err != nil {
		return nil, err
	}
	return NewAesCtrCipherWithKeyIV(key, iv)
}

// NewAesCtrCipherWithKeyIV creates an AES-128-CTR cipher with an explicit 16-byte key and 16-byte IV.
func NewAesCtrCipherWithKeyIV(key, iv []byte) (*AesCtrCipher, error) {
	if len(key) != AES128KeySize {
		return nil, fmt.Errorf("crypto: AES-128 key must be 16 bytes, got %d", len(key))
	}
	if len(iv) != DefaultIVSize {
		return nil, fmt.Errorf("%w: got %d", ErrInvalidIV, len(iv))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	c := &AesCtrCipher{block: block}
	copy(c.iv[:], iv)
	return c, nil
}

// Encrypt encrypts plain as a single message, resetting the counter to the initial IV.
func (c *AesCtrCipher) Encrypt(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, ErrEmptyData
	}
	c.encMu.Lock()
	defer c.encMu.Unlock()

	ivCopy := c.iv
	out := make([]byte, len(plain))
	cipher.NewCTR(c.block, ivCopy[:]).XORKeyStream(out, plain)
	return out, nil
}

// Decrypt decrypts ciphertext as a single message, resetting the counter to the initial IV.
func (c *AesCtrCipher) Decrypt(ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 {
		return nil, ErrEmptyData
	}
	c.decMu.Lock()
	defer c.decMu.Unlock()

	ivCopy := c.iv
	out := make([]byte, len(ciphertext))
	cipher.NewCTR(c.block, ivCopy[:]).XORKeyStream(out, ciphertext)
	return out, nil
}

// NewStream returns a stateful cipher.Stream starting at the cipher's initial IV for multi-chunk file/clipboard streaming.
func (c *AesCtrCipher) NewStream() cipher.Stream {
	ivCopy := c.iv
	return cipher.NewCTR(c.block, ivCopy[:])
}

// GenerateIVString generates 16 cryptographically random bytes and returns their standard Base64 string,
// matching IvGenerator.GenerateIvString(16).
func GenerateIVString() (string, error) {
	buf := make([]byte, DefaultIVSize)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}

// DecodeIVString Base64-decodes a 16-byte IV string, tolerating trailing whitespace/newlines from Android Base64.DEFAULT.
func DecodeIVString(ivString string) ([]byte, error) {
	iv, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ivString))
	if err != nil {
		return nil, fmt.Errorf("crypto: decode IV base64: %w", err)
	}
	if len(iv) != DefaultIVSize {
		return nil, fmt.Errorf("%w: decoded %d bytes", ErrInvalidIV, len(iv))
	}
	return iv, nil
}
