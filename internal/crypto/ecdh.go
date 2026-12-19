package crypto

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"math/big"
)

const (
	NonceSize         = 32
	AuthKeySize       = 32
	WrappedSessionLen = 48
	P256SPKIDERLen    = 91
)

var (
	ErrInvalidPublicKey   = errors.New("crypto: invalid NIST P-256 SPKI public key")
	ErrInvalidAuthKey     = errors.New("crypto: authKey must be 32 bytes")
	ErrInvalidSessionWrap = errors.New("crypto: wrapped sessionKey must be 48 bytes and unwrap to 32 bytes")
)

var (
	twoPow32 = new(big.Int).Lsh(big.NewInt(1), 32)
	tenPow6  = big.NewInt(1_000_000)
)

// P256KeyPair holds an ephemeral NIST P-256 ECDH keypair and its 91-byte ASN.1 DER SubjectPublicKeyInfo representation.
type P256KeyPair struct {
	Private      *ecdh.PrivateKey
	Public       *ecdh.PublicKey
	PublicKeyDER []byte
}

// GenerateP256KeyPair generates a fresh NIST P-256 ECDH keypair and marshals its SPKI DER bytes.
func GenerateP256KeyPair() (*P256KeyPair, error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	pub := priv.PublicKey()
	der, err := MarshalP256SPKIPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return &P256KeyPair{
		Private:      priv,
		Public:       pub,
		PublicKeyDER: der,
	}, nil
}

// MarshalP256SPKIPublicKey encodes a P-256 ECDH public key into a 91-byte ASN.1 DER SubjectPublicKeyInfo structure,
// matching BouncyCastle SubjectPublicKeyInfoFactory.CreateSubjectPublicKeyInfo.
func MarshalP256SPKIPublicKey(pub *ecdh.PublicKey) ([]byte, error) {
	if pub == nil || pub.Curve() != ecdh.P256() {
		return nil, ErrInvalidPublicKey
	}
	raw := pub.Bytes() // 65-byte uncompressed point: 0x04 || X (32B) || Y (32B)
	if len(raw) != 65 || raw[0] != 0x04 {
		return nil, ErrInvalidPublicKey
	}
	ecdsaPub := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(raw[1:33]),
		Y:     new(big.Int).SetBytes(raw[33:65]),
	}
	return x509.MarshalPKIXPublicKey(ecdsaPub)
}

var (
	oidPublicKeyECDSA = asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}
	oidNamedCurveP256 = asn1.ObjectIdentifier{1, 2, 840, 10045, 3, 1, 7}
	oidPrimeField     = asn1.ObjectIdentifier{1, 2, 840, 10045, 1, 1}
)

type spkiPublicKey struct {
	Algorithm        pkix.AlgorithmIdentifier
	SubjectPublicKey asn1.BitString
}

type ecFieldID struct {
	FieldType  asn1.ObjectIdentifier
	Parameters *big.Int
}

type ecCurve struct {
	A    []byte
	B    []byte
	Seed asn1.BitString `asn1:"optional"`
}

type specifiedECDomain struct {
	Version  int
	FieldID  ecFieldID
	Curve    ecCurve
	Base     []byte
	Order    *big.Int
	Cofactor *big.Int `asn1:"optional"`
}

// ParseP256SPKIPublicKey parses a DER-encoded SubjectPublicKeyInfo structure into a validated NIST P-256 ECDH public key.
// In addition to standard named-curve SPKI (prime256v1 OID), it also accepts explicit EC domain parameters
// (SpecifiedECDomain, as emitted by Android/BouncyCastle) and both uncompressed and compressed P-256 points.
func ParseP256SPKIPublicKey(der []byte) (*ecdh.PublicKey, error) {
	if anyPub, err := x509.ParsePKIXPublicKey(der); err == nil {
		ecdsaPub, ok := anyPub.(*ecdsa.PublicKey)
		if !ok || ecdsaPub.Curve != elliptic.P256() {
			return nil, ErrInvalidPublicKey
		}
		return ecdsaPub.ECDH()
	}

	var spki spkiPublicKey
	rest, err := asn1.Unmarshal(der, &spki)
	if err != nil || len(rest) != 0 {
		return nil, fmt.Errorf("%w: asn1 unmarshal SPKI: %v", ErrInvalidPublicKey, err)
	}
	if !spki.Algorithm.Algorithm.Equal(oidPublicKeyECDSA) {
		return nil, fmt.Errorf("%w: unexpected algorithm OID %v", ErrInvalidPublicKey, spki.Algorithm.Algorithm)
	}

	params := spki.Algorithm.Parameters
	switch {
	case len(params.FullBytes) == 0 || params.Tag == asn1.TagNull:
		// Implicitly P-256
	case params.Tag == asn1.TagOID:
		var curveOID asn1.ObjectIdentifier
		if pRest, pErr := asn1.Unmarshal(params.FullBytes, &curveOID); pErr != nil || len(pRest) != 0 || !curveOID.Equal(oidNamedCurveP256) {
			return nil, fmt.Errorf("%w: unsupported named curve OID %v", ErrInvalidPublicKey, curveOID)
		}
	case params.Tag == asn1.TagSequence:
		if err := validateExplicitP256Domain(params.FullBytes); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPublicKey, err)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported EC parameters tag 0x%02x", ErrInvalidPublicKey, params.Tag)
	}

	if spki.SubjectPublicKey.BitLength%8 != 0 || len(spki.SubjectPublicKey.Bytes) == 0 {
		return nil, fmt.Errorf("%w: invalid subjectPublicKey bit string", ErrInvalidPublicKey)
	}
	return parseP256Point(spki.SubjectPublicKey.Bytes)
}

func validateExplicitP256Domain(raw []byte) error {
	var domain specifiedECDomain
	rest, err := asn1.Unmarshal(raw, &domain)
	if err != nil || len(rest) != 0 {
		return fmt.Errorf("invalid SpecifiedECDomain: %w", err)
	}
	if domain.Version != 1 {
		return fmt.Errorf("unsupported SpecifiedECDomain version %d", domain.Version)
	}
	if !domain.FieldID.FieldType.Equal(oidPrimeField) || domain.FieldID.Parameters == nil {
		return errors.New("unsupported EC field type")
	}

	p256 := elliptic.P256().Params()
	if domain.FieldID.Parameters.Cmp(p256.P) != 0 {
		return errors.New("explicit curve prime P does not match NIST P-256")
	}
	p256A := new(big.Int).Sub(p256.P, big.NewInt(3))
	if new(big.Int).SetBytes(domain.Curve.A).Cmp(p256A) != 0 {
		return errors.New("explicit curve parameter A does not match NIST P-256")
	}
	if new(big.Int).SetBytes(domain.Curve.B).Cmp(p256.B) != 0 {
		return errors.New("explicit curve parameter B does not match NIST P-256")
	}
	if domain.Order == nil || domain.Order.Cmp(p256.N) != 0 {
		return errors.New("explicit curve order N does not match NIST P-256")
	}
	if domain.Cofactor != nil && domain.Cofactor.Cmp(big.NewInt(1)) != 0 {
		return errors.New("explicit curve cofactor does not match NIST P-256")
	}

	gx, gy, err := unmarshalP256Coords(domain.Base)
	if err != nil || gx.Cmp(p256.Gx) != 0 || gy.Cmp(p256.Gy) != 0 {
		return errors.New("explicit curve base point G does not match NIST P-256")
	}
	return nil
}

func parseP256Point(pt []byte) (*ecdh.PublicKey, error) {
	if len(pt) == 65 && pt[0] == 0x04 {
		pub, err := ecdh.P256().NewPublicKey(pt)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPublicKey, err)
		}
		return pub, nil
	}
	if len(pt) == 33 && (pt[0] == 0x02 || pt[0] == 0x03) {
		x, y := elliptic.UnmarshalCompressed(elliptic.P256(), pt)
		if x == nil || y == nil {
			return nil, fmt.Errorf("%w: invalid compressed P-256 point", ErrInvalidPublicKey)
		}
		var uncompressed [65]byte
		uncompressed[0] = 0x04
		x.FillBytes(uncompressed[1:33])
		y.FillBytes(uncompressed[33:65])
		pub, err := ecdh.P256().NewPublicKey(uncompressed[:])
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPublicKey, err)
		}
		return pub, nil
	}
	return nil, fmt.Errorf("%w: unexpected EC point length %d", ErrInvalidPublicKey, len(pt))
}

func unmarshalP256Coords(pt []byte) (*big.Int, *big.Int, error) {
	pub, err := parseP256Point(pt)
	if err != nil {
		return nil, nil, err
	}
	raw := pub.Bytes()
	return new(big.Int).SetBytes(raw[1:33]), new(big.Int).SetBytes(raw[33:65]), nil
}

// ComputeSharedSecret computes the ECDH shared secret with remotePub and encodes the X coordinate using
// BouncyCastle's signed two's-complement BigInteger.ToByteArray() representation (matching EcdhHelper.GetSecret()).
func (kp *P256KeyPair) ComputeSharedSecret(remotePub *ecdh.PublicKey) ([]byte, error) {
	if kp == nil || kp.Private == nil || remotePub == nil {
		return nil, ErrInvalidPublicKey
	}
	rawX, err := kp.Private.ECDH(remotePub)
	if err != nil {
		return nil, err
	}
	return SignedBigIntBytes(rawX), nil
}

// SignedBigIntBytes converts an unsigned big-endian integer (such as a 32-byte P-256 X coordinate)
// into minimal signed two's-complement big-endian bytes, matching Org.BouncyCastle.Math.BigInteger.ToByteArray():
//   - Leading 0x00 bytes are stripped.
//   - If the value is zero, returns []byte{0x00}.
//   - If the most significant remaining byte has bit 7 set (>= 0x80), a 0x00 sign byte is prepended.
func SignedBigIntBytes(unsignedBE []byte) []byte {
	trimmed := bytes.TrimLeft(unsignedBE, "\x00")
	if len(trimmed) == 0 {
		return []byte{0x00}
	}
	if trimmed[0]&0x80 != 0 {
		out := make([]byte, 1+len(trimmed))
		copy(out[1:], trimmed)
		return out
	}
	out := make([]byte, len(trimmed))
	copy(out, trimmed)
	return out
}

// DeriveDeviceAndAuthKeys computes SHA-512(secret) and splits it into dk (bytes 0..31) and sk/authKey (bytes 32..63).
func DeriveDeviceAndAuthKeys(secret []byte) (dk [32]byte, authKey [32]byte) {
	sum := sha512.Sum512(secret)
	copy(dk[:], sum[:32])
	copy(authKey[:], sum[32:64])
	return dk, authKey
}

// CalculatePIN reproduces RegistrationManagerBase.CalculatePIN(byte[] data):
//
//	new BigInteger(data).Mod(2^32).Mod(10^6).ToString(10)
//
// where BigInteger(data) interprets data as signed two's-complement big-endian and Mod is Euclidean (always >= 0).
// Note: Samsung Flow does NOT pad leading zeros when the result is < 100000.
func CalculatePIN(data []byte) string {
	if len(data) == 0 {
		return "0"
	}
	// Interpret data as signed two's-complement big-endian.
	val := new(big.Int).SetBytes(data)
	if data[0]&0x80 != 0 {
		twoPowBits := new(big.Int).Lsh(big.NewInt(1), uint(len(data)*8))
		val.Sub(val, twoPowBits)
	}
	// Euclidean modulo 2^32 (always in [0, 2^32 - 1]), then modulo 10^6.
	val.Mod(val, twoPow32)
	val.Mod(val, tenPow6)
	return val.Text(10)
}

// HMACSHA256 computes HMAC-SHA256(key, chunks...).
func HMACSHA256(key []byte, chunks ...[]byte) []byte {
	mac := hmac.New(sha256.New, key)
	for _, c := range chunks {
		mac.Write(c)
	}
	return mac.Sum(nil)
}

// ComputeV15Confirmation computes the v15 RegistrationPublicResponse commitment:
// HMAC-SHA256(key = remoteNonce, data = remotePubDER || localPubDER || 0x00).
func ComputeV15Confirmation(remoteNonce, remotePubDER, localPubDER []byte) []byte {
	return HMACSHA256(remoteNonce, remotePubDER, localPubDER, []byte{0x00})
}

// VerifyV15Confirmation verifies the Phone's 32-byte commitment in RegistrationPublicResponse (0x0181)
// once the Phone reveals remoteNonce in RegistrationNonceResponse (0x0183).
func VerifyV15Confirmation(remoteNonce, remotePubDER, localPubDER, remoteConfirmation []byte) bool {
	expected := ComputeV15Confirmation(remoteNonce, remotePubDER, localPubDER)
	return hmac.Equal(expected, remoteConfirmation)
}

// ComputeV15PIN computes the v15 RegistrationV2Manager pairing PIN:
// CalculatePIN(HMAC-SHA256(key = localChallenge2, data = localPubDER || remotePubDER || remoteNonce)).
// Note the public-key order reversal relative to ComputeV15Confirmation!
func ComputeV15PIN(localChallenge2, localPubDER, remotePubDER, remoteNonce []byte) string {
	mac := HMACSHA256(localChallenge2, localPubDER, remotePubDER, remoteNonce)
	return CalculatePIN(mac)
}

// VerifyLegacyChallenge verifies the legacy (< v15) RegistrationResponse (0x0176) challenge HMAC:
// HMAC-SHA256(key = secret, data = localChallenge1).
func VerifyLegacyChallenge(secret, localChallenge1, remoteChallengeMAC []byte) bool {
	expected := HMACSHA256(secret, localChallenge1)
	return hmac.Equal(expected, remoteChallengeMAC)
}

// RandomBytes returns n cryptographically secure random bytes.
func RandomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// ComputeAuthSrvHMAC computes srvHMAC for AuthCDF (0x0178):
// HMAC-SHA256(key = authKey, data = srvNonce || dkNonce || skNonce).
// Note that dkNonce precedes skNonce in the HMAC input!
func ComputeAuthSrvHMAC(authKey, srvNonce, dkNonce, skNonce []byte) []byte {
	return HMACSHA256(authKey, srvNonce, dkNonce, skNonce)
}

// VerifyAuthSkHMAC verifies skHMAC in AuthCDFResponse (0x0179):
// HMAC-SHA256(key = authKey, data = dkHMAC || skNonce).
func VerifyAuthSkHMAC(authKey, dkHMAC, skNonce, skHMAC []byte) bool {
	expected := HMACSHA256(authKey, dkHMAC, skNonce)
	return hmac.Equal(expected, skHMAC)
}

// WrapSessionKey encrypts a 32-byte sessionKey contribution with AES-128-CBC/PKCS7 using authKey (key=authKey[0:16], iv=authKey[16:32]),
// producing the 48-byte ciphertext transmitted in AuthCDF / AuthCDFResponse.
func WrapSessionKey(authKey, plainSessionKey []byte) ([]byte, error) {
	if len(authKey) != AuthKeySize {
		return nil, ErrInvalidAuthKey
	}
	if len(plainSessionKey) != SessionKeySourceSize {
		return nil, ErrInvalidKeySource
	}
	c, err := NewAesCbcCipher(authKey)
	if err != nil {
		return nil, err
	}
	return c.Encrypt(plainSessionKey)
}

// UnwrapSessionKey decrypts a 48-byte wrapped sessionKey from AuthCDF / AuthCDFResponse using authKey,
// returning the 32-byte raw sessionKey contribution.
func UnwrapSessionKey(authKey, wrapped []byte) ([]byte, error) {
	if len(authKey) != AuthKeySize {
		return nil, ErrInvalidAuthKey
	}
	if len(wrapped) != WrappedSessionLen {
		return nil, fmt.Errorf("%w: got %d ciphertext bytes", ErrInvalidSessionWrap, len(wrapped))
	}
	c, err := NewAesCbcCipher(authKey)
	if err != nil {
		return nil, err
	}
	plain, err := c.Decrypt(wrapped)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSessionWrap, err)
	}
	if len(plain) != SessionKeySourceSize {
		return nil, fmt.Errorf("%w: unwrapped %d bytes", ErrInvalidSessionWrap, len(plain))
	}
	return plain, nil
}

// DeriveFinalSessionKey reproduces SessionKeyGenerator.CreateSessionKey:
// HMAC-SHA256(key = remoteSessionKey, data = localSessionKey).
// Note: remoteSessionKey is the HMAC key and localSessionKey is the HMAC message!
func DeriveFinalSessionKey(remoteSessionKey, localSessionKey []byte) []byte {
	return HMACSHA256(remoteSessionKey, localSessionKey)
}
