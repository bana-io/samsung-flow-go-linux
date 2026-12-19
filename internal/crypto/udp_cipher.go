package crypto

import (
	"encoding/base64"
	"sync"
)

const udpKeySeed = "com.samsung.android.galaxycontinuity"

var (
	udpCipherOnce sync.Once
	udpKey        [AES128KeySize]byte
	udpCipherInst *AesCbcCipher
)

// DeriveUDPKey reproduces UdpAdvertisingMessage.CreateKey() from Samsung.SamsungFlow.Connection.dll:
//  1. Encrypt UTF-8 "com.samsung.android.galaxycontinuity" with AES-128-CBC/PKCS7 using key="com.samsung.andr" and IV=0x00*16.
//  2. Base64-encode the resulting 48-byte ciphertext and take the first 16 ASCII bytes ("9YZ9XXb3R3F9E57c").
func DeriveUDPKey() [AES128KeySize]byte {
	udpCipherOnce.Do(func() {
		seed := []byte(udpKeySeed)
		var zeroIV [DefaultIVSize]byte
		tmpCipher, err := NewAesCbcCipherWithKeyIV(seed[:AES128KeySize], zeroIV[:])
		if err != nil {
			panic(err)
		}
		enc, err := tmpCipher.Encrypt(seed)
		if err != nil {
			panic(err)
		}
		b64 := base64.StdEncoding.EncodeToString(enc)
		copy(udpKey[:], []byte(b64[:AES128KeySize]))

		udpCipherInst, err = NewAesCbcCipherWithKeyIV(udpKey[:], zeroIV[:])
		if err != nil {
			panic(err)
		}
	})
	return udpKey
}

// EncryptUDP encrypts a raw UDP discovery JSON payload with Samsung Flow's UDP AES-128-CBC/PKCS7 cipher (IV = 16 zero bytes).
func EncryptUDP(plainJSON []byte) ([]byte, error) {
	DeriveUDPKey()
	return udpCipherInst.Encrypt(plainJSON)
}

// DecryptUDP decrypts a raw UDP discovery datagram payload with Samsung Flow's UDP AES-128-CBC/PKCS7 cipher (IV = 16 zero bytes).
func DecryptUDP(datagram []byte) ([]byte, error) {
	DeriveUDPKey()
	return udpCipherInst.Decrypt(datagram)
}
