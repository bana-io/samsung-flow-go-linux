package crypto

import (
	"bytes"
	"crypto/elliptic"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"strconv"
	"testing"
)

func TestDeriveUDPKeyAndEncryptDecrypt(t *testing.T) {
	key := DeriveUDPKey()
	if string(key[:]) != "9YZ9XXb3R3F9E57c" {
		t.Fatalf("DeriveUDPKey = %q, want %q", string(key[:]), "9YZ9XXb3R3F9E57c")
	}
	if hex.EncodeToString(key[:]) != "39595a39585862335233463945353763" {
		t.Fatalf("unexpected UDP key hex: %s", hex.EncodeToString(key[:]))
	}

	// 195-byte JSON should produce 208-byte UDP ciphertext (195 + 13 bytes PKCS#7 padding), matching 00.pcapng!
	sample := bytes.Repeat([]byte("A"), 195)
	enc, err := EncryptUDP(sample)
	if err != nil {
		t.Fatal(err)
	}
	if len(enc) != 208 {
		t.Fatalf("expected 208-byte ciphertext for 195-byte payload, got %d", len(enc))
	}
	dec, err := DecryptUDP(enc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(dec, sample) {
		t.Fatalf("decrypted UDP payload mismatch")
	}
}

func TestPKCS7Validation(t *testing.T) {
	padded, err := PKCS7Pad([]byte("hello"), 16)
	if err != nil {
		t.Fatal(err)
	}
	if len(padded) != 16 || padded[15] != 11 {
		t.Fatalf("unexpected PKCS7Pad output: %x", padded)
	}
	unpadded, err := PKCS7Unpad(padded, 16)
	if err != nil || string(unpadded) != "hello" {
		t.Fatalf("PKCS7Unpad failed: %q, err=%v", unpadded, err)
	}

	// Tamper one padding byte
	padded[14] ^= 0x01
	if _, err := PKCS7Unpad(padded, 16); err == nil {
		t.Fatal("expected error for corrupted PKCS#7 padding")
	}
}

func TestSignedBigIntBytes(t *testing.T) {
	// Case 1: MSB >= 0x80 -> prepends 0x00 (33 bytes)
	high := append([]byte{0x80}, bytes.Repeat([]byte{0x11}, 31)...)
	gotHigh := SignedBigIntBytes(high)
	if len(gotHigh) != 33 || gotHigh[0] != 0x00 || gotHigh[1] != 0x80 {
		t.Fatalf("expected 33-byte 0x00-prefixed output, got len=%d %x", len(gotHigh), gotHigh)
	}

	// Case 2: MSB in 0x01..0x7f -> exact 32 bytes
	mid := append([]byte{0x7F}, bytes.Repeat([]byte{0x22}, 31)...)
	gotMid := SignedBigIntBytes(mid)
	if len(gotMid) != 32 || !bytes.Equal(gotMid, mid) {
		t.Fatalf("expected 32-byte unchanged output, got len=%d", len(gotMid))
	}

	// Case 3: Leading zero followed by >= 0x80 -> strips zeros, prepends one 0x00 -> 32 bytes
	leadHigh := append([]byte{0x00, 0x00, 0xAB}, bytes.Repeat([]byte{0x33}, 29)...)
	gotLeadHigh := SignedBigIntBytes(leadHigh)
	if len(gotLeadHigh) != 31 || gotLeadHigh[0] != 0x00 || gotLeadHigh[1] != 0xAB {
		t.Fatalf("expected 31-byte output with single 0x00 sign byte, got len=%d %x", len(gotLeadHigh), gotLeadHigh[:4])
	}

	// Case 4: Leading zero followed by < 0x80 -> strips zeros -> 30 bytes
	leadLow := append([]byte{0x00, 0x00, 0x45}, bytes.Repeat([]byte{0x33}, 29)...)
	gotLeadLow := SignedBigIntBytes(leadLow)
	if len(gotLeadLow) != 30 || gotLeadLow[0] != 0x45 {
		t.Fatalf("expected 30-byte output, got len=%d", len(gotLeadLow))
	}

	// Case 5: All zero
	if gotZero := SignedBigIntBytes([]byte{0, 0, 0}); !bytes.Equal(gotZero, []byte{0}) {
		t.Fatalf("expected [0], got %v", gotZero)
	}
}

func TestCalculatePINEquivalenceAndNoZeroPad(t *testing.T) {
	// Verify unpadded small value (< 100000)
	small := make([]byte, 32)
	binary.BigEndian.PutUint32(small[28:], 48291)
	if got := CalculatePIN(small); got != "48291" {
		t.Fatalf("CalculatePIN = %q, want 48291", got)
	}

	// Verify signed negative HMAC (MSB >= 0x80) matches unsigned last-4-bytes mod 10^6
	for i := 0; i < 200; i++ {
		rnd, err := RandomBytes(32)
		if err != nil {
			t.Fatal(err)
		}
		rnd[0] |= 0x80 // force negative two's complement
		u32 := binary.BigEndian.Uint32(rnd[28:32])
		want := strconv.FormatUint(uint64(u32%1_000_000), 10)
		if got := CalculatePIN(rnd); got != want {
			t.Fatalf("CalculatePIN(%x) = %q, want %q", rnd, got, want)
		}
	}
}

func TestECDHAndSessionKeyWrapRoundTrip(t *testing.T) {
	pcKP, err := GenerateP256KeyPair()
	if err != nil {
		t.Fatal(err)
	}
	phoneKP, err := GenerateP256KeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if len(pcKP.PublicKeyDER) != P256SPKIDERLen || len(phoneKP.PublicKeyDER) != P256SPKIDERLen {
		t.Fatalf("expected 91-byte SPKI DER keys, got %d and %d", len(pcKP.PublicKeyDER), len(phoneKP.PublicKeyDER))
	}

	parsedPhonePub, err := ParseP256SPKIPublicKey(phoneKP.PublicKeyDER)
	if err != nil {
		t.Fatal(err)
	}
	parsedPCPub, err := ParseP256SPKIPublicKey(pcKP.PublicKeyDER)
	if err != nil {
		t.Fatal(err)
	}

	secPC, err := pcKP.ComputeSharedSecret(parsedPhonePub)
	if err != nil {
		t.Fatal(err)
	}
	secPhone, err := phoneKP.ComputeSharedSecret(parsedPCPub)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(secPC, secPhone) {
		t.Fatal("ECDH shared secrets do not match")
	}

	_, authKey := DeriveDeviceAndAuthKeys(secPC)
	rawSession, err := RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := WrapSessionKey(authKey[:], rawSession)
	if err != nil {
		t.Fatal(err)
	}
	if len(wrapped) != WrappedSessionLen {
		t.Fatalf("expected 48-byte wrapped session key, got %d", len(wrapped))
	}
	unwrapped, err := UnwrapSessionKey(authKey[:], wrapped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unwrapped, rawSession) {
		t.Fatal("unwrapped session key mismatch")
	}
}

func TestSessionCiphersResetAndStreaming(t *testing.T) {
	keySource, err := RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	cbc, err := NewAesCbcCipher(keySource)
	if err != nil {
		t.Fatal(err)
	}
	// Two identical plaintexts must produce identical ciphertexts because DoFinal resets IV each packet.
	c1, err := cbc.Encrypt([]byte(`{"CMD":"RecvHandshakeCommand","VERSION":14}`))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := cbc.Encrypt([]byte(`{"CMD":"RecvHandshakeCommand","VERSION":14}`))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c1, c2) {
		t.Fatal("AesCbcCipher did not reset IV between packets")
	}
	p1, err := cbc.Decrypt(c1)
	if err != nil || string(p1) != `{"CMD":"RecvHandshakeCommand","VERSION":14}` {
		t.Fatalf("AesCbcCipher decrypt failed: %q, err=%v", p1, err)
	}

	// Dynamic IV CTR streaming across unequal chunk sizes
	ivStr, err := GenerateIVString()
	if err != nil {
		t.Fatal(err)
	}
	ctrEnc, err := NewAesCtrCipherDynamic(keySource, ivStr+"\n", true)
	if err != nil {
		t.Fatal(err)
	}
	ctrDec, err := NewAesCtrCipherDynamic(keySource, ivStr, true)
	if err != nil {
		t.Fatal(err)
	}

	fileData, err := RandomBytes(100_003)
	if err != nil {
		t.Fatal(err)
	}
	encStream := ctrEnc.NewStream()
	cipherBuf := make([]byte, len(fileData))
	encStream.XORKeyStream(cipherBuf[:50_000], fileData[:50_000])
	encStream.XORKeyStream(cipherBuf[50_000:], fileData[50_000:])

	decStream := ctrDec.NewStream()
	plainBuf := make([]byte, len(fileData))
	decStream.XORKeyStream(plainBuf[:17_777], cipherBuf[:17_777])
	decStream.XORKeyStream(plainBuf[17_777:], cipherBuf[17_777:])

	if !bytes.Equal(plainBuf, fileData) {
		t.Fatal("AES-CTR multi-chunk stream round-trip failed")
	}
}

func TestParseP256SPKIExplicitParametersAndCompressed(t *testing.T) {
	kp, err := GenerateP256KeyPair()
	if err != nil {
		t.Fatal(err)
	}
	p256 := elliptic.P256().Params()
	p256A := new(big.Int).Sub(p256.P, big.NewInt(3))

	var baseUncompressed [65]byte
	baseUncompressed[0] = 0x04
	p256.Gx.FillBytes(baseUncompressed[1:33])
	p256.Gy.FillBytes(baseUncompressed[33:65])

	domain := specifiedECDomain{
		Version: 1,
		FieldID: ecFieldID{
			FieldType:  oidPrimeField,
			Parameters: p256.P,
		},
		Curve: ecCurve{
			A: p256A.Bytes(),
			B: p256.B.Bytes(),
		},
		Base:     baseUncompressed[:],
		Order:    p256.N,
		Cofactor: big.NewInt(1),
	}
	domainDER, err := asn1.Marshal(domain)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Explicit P-256 parameters + uncompressed point (Android / BouncyCastle style)
	explicitUncomp, err := asn1.Marshal(spkiPublicKey{
		Algorithm: pkix.AlgorithmIdentifier{
			Algorithm:  oidPublicKeyECDSA,
			Parameters: asn1.RawValue{FullBytes: domainDER},
		},
		SubjectPublicKey: asn1.BitString{
			Bytes:     kp.Public.Bytes(),
			BitLength: len(kp.Public.Bytes()) * 8,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseP256SPKIPublicKey(explicitUncomp)
	if err != nil {
		t.Fatalf("ParseP256SPKIPublicKey(explicit uncompressed) failed: %v", err)
	}
	if !bytes.Equal(parsed.Bytes(), kp.Public.Bytes()) {
		t.Fatal("parsed explicit uncompressed key mismatch")
	}

	// 2. Explicit P-256 parameters + compressed point
	raw := kp.Public.Bytes()
	comp := elliptic.MarshalCompressed(elliptic.P256(), new(big.Int).SetBytes(raw[1:33]), new(big.Int).SetBytes(raw[33:65]))
	explicitComp, err := asn1.Marshal(spkiPublicKey{
		Algorithm: pkix.AlgorithmIdentifier{
			Algorithm:  oidPublicKeyECDSA,
			Parameters: asn1.RawValue{FullBytes: domainDER},
		},
		SubjectPublicKey: asn1.BitString{
			Bytes:     comp,
			BitLength: len(comp) * 8,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	parsedComp, err := ParseP256SPKIPublicKey(explicitComp)
	if err != nil {
		t.Fatalf("ParseP256SPKIPublicKey(explicit compressed) failed: %v", err)
	}
	if !bytes.Equal(parsedComp.Bytes(), kp.Public.Bytes()) {
		t.Fatal("parsed explicit compressed key mismatch")
	}

	// 3. Reject explicit parameters with wrong curve order
	badDomain := domain
	badDomain.Order = new(big.Int).Sub(p256.N, big.NewInt(1))
	badDomainDER, err := asn1.Marshal(badDomain)
	if err != nil {
		t.Fatal(err)
	}
	badSPKI, err := asn1.Marshal(spkiPublicKey{
		Algorithm: pkix.AlgorithmIdentifier{
			Algorithm:  oidPublicKeyECDSA,
			Parameters: asn1.RawValue{FullBytes: badDomainDER},
		},
		SubjectPublicKey: asn1.BitString{
			Bytes:     kp.Public.Bytes(),
			BitLength: len(kp.Public.Bytes()) * 8,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseP256SPKIPublicKey(badSPKI); err == nil {
		t.Fatal("expected error for explicit curve with wrong order")
	}
}
