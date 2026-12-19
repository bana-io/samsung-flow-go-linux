package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
)

var (
	ErrWrongRegistrationOrder = errors.New("auth: phone sent legacy 0x0176 response while advertising protocol VERSION >= 15 (code 4115)")
	ErrChallengeMismatch      = errors.New("auth: cryptographic challenge/commitment verification failed (code 4116)")
	ErrPinRejected            = errors.New("auth: PIN confirmation canceled or rejected")
	ErrSkHMACMismatch         = errors.New("auth: AuthCDFResponse skHMAC verification failed")
	ErrUnsupportedVersion     = errors.New("auth: phone authentication protocol version is below minimum (9)")
)

// PinConfirmFunc displays the calculated PIN to the user and returns true when accepted (or false if canceled).
// Note: Samsung Flow on Windows displays the PIN and allows confirming immediately or auto-confirming on PC while waiting for the user to tap OK on the phone.
type PinConfirmFunc func(ctx context.Context, pin string, remoteDeviceName string) (bool, error)

// AuthResult contains the authenticated device metadata, persistent 32-byte AuthKey (sk),
// derived 32-byte FinalSessionKey (16B AES key + 16B IV), and dynamic Notification port.
type AuthResult struct {
	DeviceID        string
	DeviceName      string
	DeviceType      int
	MACAddress      string
	ProtocolVersion int
	NotiWiFiPort    int
	AuthKey         [32]byte
	FinalSessionKey [32]byte
}

// Client performs Samsung Flow pairing (RegisterCDF / RegisterNonce / PinConfirm) and session authentication (AuthCDF).
type Client struct {
	Local       identity.LocalIdentity
	DialTimeout time.Duration
	StepTimeout time.Duration
	Logger      *slog.Logger
}

func (c *Client) log() *slog.Logger {
	if c.Logger != nil {
		return c.Logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// NewClient constructs an authentication client with sensible timeouts.
func NewClient(local identity.LocalIdentity) *Client {
	return &Client{
		Local:       local,
		DialTimeout: 10 * time.Second,
		StepTimeout: 60 * time.Second,
	}
}

// Pair dials addr over TCP, executes ECDH pairing (v15 RegistrationV2Manager or <v15 RegistrationLegacyManager),
// performs bidirectional PIN confirmation, and completes initial enrollment via AuthCDF (isEnrollRequest: true).
func (c *Client) Pair(ctx context.Context, addr string, onPin PinConfirmFunc) (*AuthResult, error) {
	c.log().Info("auth: dialing phone for pairing", "addr", addr)
	dialer := net.Dialer{Timeout: c.dialTimeout()}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("auth: connect %s: %w", addr, err)
	}
	defer conn.Close()
	return c.PairConn(ctx, conn, onPin)
}

// PairConn runs the complete Pairing + Enrollment AuthCDF flow over an already-established stream (TCP or Bluetooth RFCOMM).
func (c *Client) PairConn(ctx context.Context, conn net.Conn, onPin PinConfirmFunc) (*AuthResult, error) {
	stopCancel := watchContextDeadline(ctx, conn)
	defer stopCancel()

	kp, err := crypto.GenerateP256KeyPair()
	if err != nil {
		return nil, err
	}
	challenge1, err := crypto.RandomBytes(crypto.NonceSize)
	if err != nil {
		return nil, err
	}

	regBody := RegisterRequestBody{
		PublicKey:        base64.StdEncoding.EncodeToString(kp.PublicKeyDER),
		Challenge:        base64.StdEncoding.EncodeToString(challenge1),
		RFCOMMServiceID:  RFCOMMPhoneTriggerUUID,
		ManufacturerType: ManufacturerNonSamsung,
		IsPinAvailable:   false,
		DeviceName:       c.Local.DeviceName,
	}
	regEnv, err := NewRequestEnvelope("RegisterCDF", regBody, c.Local.DeviceID, c.Local.BluetoothMAC, c.Local.DeviceName)
	if err != nil {
		return nil, err
	}

	_ = conn.SetDeadline(time.Now().Add(c.stepTimeout()))
	c.log().Info("auth: sending RegisterCDF (0x0175)", "localDeviceId", c.Local.DeviceID, "localName", c.Local.DeviceName)
	if err := WriteFrame(conn, SubTagRegistrationRequest, regEnv); err != nil {
		return nil, fmt.Errorf("auth: send RegisterCDF: %w", err)
	}

	frame, respEnv, err := readResponseEnvelope(conn)
	if err != nil {
		return nil, fmt.Errorf("auth: read RegisterCDF response: %w", err)
	}
	c.log().Info("auth: received registration response",
		"subTag", fmt.Sprintf("0x%02x", frame.SubTag),
		"statusCode", respEnv.StatusCode,
		"version", respEnv.Version,
		"remoteDeviceId", respEnv.DeviceID,
		"remoteDeviceName", respEnv.DeviceName,
	)
	if respEnv.StatusCode != StatusSuccess {
		return nil, fmt.Errorf("auth: RegisterCDF rejected with status %d", respEnv.StatusCode)
	}
	if respEnv.Version > 0 && respEnv.Version < MinSupportedVersion {
		return nil, fmt.Errorf("%w: got %d", ErrUnsupportedVersion, respEnv.Version)
	}

	var (
		authKey [32]byte
		pin     string
	)

	switch frame.SubTag {
	case SubTagRegistrationPublicResponse:
		// Modern v15 RegistrationV2Manager commitment flow (4.9.1902.0)
		var pubResp RegisterResponseBody
		if err := respEnv.UnmarshalBody(&pubResp); err != nil {
			return nil, err
		}
		remotePubDER, err := DecodeBase64Field(pubResp.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("auth: decode v15 remote pubkey: %w", err)
		}
		remotePub, err := crypto.ParseP256SPKIPublicKey(remotePubDER)
		if err != nil {
			c.log().Error("auth: failed to parse v15 remote public key", "derLen", len(remotePubDER), "err", err)
			return nil, err
		}
		remoteConfirmation, err := DecodeBase64Field(pubResp.Challenge)
		if err != nil || len(remoteConfirmation) != crypto.NonceSize {
			return nil, fmt.Errorf("auth: invalid v15 remote confirmation")
		}

		challenge2, err := crypto.RandomBytes(crypto.NonceSize)
		if err != nil {
			return nil, err
		}
		nonceBody := RegisterRequestBody{
			PublicKey:        "",
			Challenge:        base64.StdEncoding.EncodeToString(challenge2),
			RFCOMMServiceID:  RFCOMMPhoneTriggerUUID,
			ManufacturerType: ManufacturerNonSamsung,
			IsPinAvailable:   false,
			DeviceName:       c.Local.DeviceName,
		}
		nonceEnv, err := NewRequestEnvelope("RegisterNonce", nonceBody, c.Local.DeviceID, c.Local.BluetoothMAC, c.Local.DeviceName)
		if err != nil {
			return nil, err
		}
		c.log().Info("auth: sending v15 RegisterNonce (0x0182)")
		if err := WriteFrame(conn, SubTagRegistrationNonceRequest, nonceEnv); err != nil {
			return nil, fmt.Errorf("auth: send RegisterNonce: %w", err)
		}

		nonceFrame, nonceRespEnv, err := readResponseEnvelope(conn)
		if err != nil {
			return nil, fmt.Errorf("auth: read RegisterNonceResponse: %w", err)
		}
		c.log().Info("auth: received v15 RegisterNonceResponse", "subTag", fmt.Sprintf("0x%02x", nonceFrame.SubTag), "statusCode", nonceRespEnv.StatusCode)
		if nonceFrame.SubTag != SubTagRegistrationNonceResponse {
			return nil, fmt.Errorf("auth: expected SubTag 0x%02x, got 0x%02x", SubTagRegistrationNonceResponse, nonceFrame.SubTag)
		}
		if nonceRespEnv.StatusCode != StatusSuccess {
			return nil, fmt.Errorf("auth: RegisterNonce rejected with status %d", nonceRespEnv.StatusCode)
		}
		var nonceResp RegisterResponseBody
		if err := nonceRespEnv.UnmarshalBody(&nonceResp); err != nil {
			return nil, err
		}
		remoteNonce, err := DecodeBase64Field(nonceResp.Challenge)
		if err != nil {
			return nil, fmt.Errorf("auth: decode v15 remoteNonce: %w", err)
		}
		if len(remoteNonce) == 0 {
			return nil, fmt.Errorf("auth: empty v15 remoteNonce (raw body len=%d)", len(nonceRespEnv.BodyRaw))
		}
		c.log().Info("auth: decoded v15 remoteNonce", "len", len(remoteNonce))
		if !crypto.VerifyV15Confirmation(remoteNonce, remotePubDER, kp.PublicKeyDER, remoteConfirmation) {
			return nil, ErrChallengeMismatch
		}

		pin = crypto.ComputeV15PIN(challenge2, kp.PublicKeyDER, remotePubDER, remoteNonce)
		c.log().Info("auth: v15 commitment verified; awaiting PIN confirmation", "pin", pin, "remoteDeviceName", respEnv.DeviceName)
		if err := c.exchangePinConfirmation(ctx, conn, pin, respEnv.DeviceName, onPin); err != nil {
			return nil, err
		}

		// SecureSecretUsage (v15): derive ECDH shared secret and authKey ONLY after both sides confirm PIN.
		secret, err := kp.ComputeSharedSecret(remotePub)
		if err != nil {
			return nil, err
		}
		_, authKey = crypto.DeriveDeviceAndAuthKeys(secret)

	case SubTagRegistrationResponse:
		// Legacy (< v15) RegistrationLegacyManager flow
		if respEnv.Version >= SecureSecretVersion {
			return nil, ErrWrongRegistrationOrder
		}
		var legResp RegisterResponseBody
		if err := respEnv.UnmarshalBody(&legResp); err != nil {
			return nil, err
		}
		remotePubDER, err := DecodeBase64Field(legResp.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("auth: decode legacy remote pubkey: %w", err)
		}
		remotePub, err := crypto.ParseP256SPKIPublicKey(remotePubDER)
		if err != nil {
			c.log().Error("auth: failed to parse legacy remote public key", "derLen", len(remotePubDER), "err", err)
			return nil, err
		}
		remoteMAC, err := DecodeBase64Field(legResp.Challenge)
		if err != nil {
			return nil, fmt.Errorf("auth: decode legacy challenge HMAC: %w", err)
		}
		secret, err := kp.ComputeSharedSecret(remotePub)
		if err != nil {
			return nil, err
		}
		if !crypto.VerifyLegacyChallenge(secret, challenge1, remoteMAC) {
			return nil, ErrChallengeMismatch
		}
		pin = crypto.CalculatePIN(secret)
		c.log().Info("auth: legacy challenge verified; awaiting PIN confirmation", "pin", pin, "remoteDeviceName", respEnv.DeviceName)
		if err := c.exchangePinConfirmation(ctx, conn, pin, respEnv.DeviceName, onPin); err != nil {
			return nil, err
		}
		_, authKey = crypto.DeriveDeviceAndAuthKeys(secret)

	default:
		return nil, fmt.Errorf("auth: unexpected registration response SubTag 0x%02x", frame.SubTag)
	}

	// Complete initial enrollment immediately over the same open Auth connection with isEnrollRequest = true.
	res, err := c.authenticateConn(ctx, conn, authKey, true, false)
	if err != nil {
		return nil, err
	}
	if res.DeviceName == "" {
		res.DeviceName = respEnv.DeviceName
	}
	if res.DeviceID == "" {
		res.DeviceID = strings.ToUpper(respEnv.DeviceID)
	}
	return res, nil
}

// Authenticate dials addr over TCP and authenticates a previously paired device using its 32-byte authKey.
func (c *Client) Authenticate(ctx context.Context, addr string, authKey [32]byte, isChangeMethod bool) (*AuthResult, error) {
	dialer := net.Dialer{Timeout: c.dialTimeout()}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("auth: connect %s: %w", addr, err)
	}
	defer conn.Close()
	return c.AuthenticateConn(ctx, conn, authKey, isChangeMethod)
}

// AuthenticateConn executes AuthCDF (0x0178) -> AuthCDFResponse (0x0179) over an existing connection.
func (c *Client) AuthenticateConn(ctx context.Context, conn net.Conn, authKey [32]byte, isChangeMethod bool) (*AuthResult, error) {
	stopCancel := watchContextDeadline(ctx, conn)
	defer stopCancel()
	return c.authenticateConn(ctx, conn, authKey, false, isChangeMethod)
}

func (c *Client) authenticateConn(_ context.Context, conn net.Conn, authKey [32]byte, isEnroll, isChangeMethod bool) (*AuthResult, error) {
	_ = conn.SetDeadline(time.Now().Add(c.stepTimeout()))

	srvNonce, err := crypto.RandomBytes(crypto.NonceSize)
	if err != nil {
		return nil, err
	}
	skNonce, err := crypto.RandomBytes(crypto.NonceSize)
	if err != nil {
		return nil, err
	}
	dkNonce, err := crypto.RandomBytes(crypto.NonceSize)
	if err != nil {
		return nil, err
	}
	localSessionKey, err := crypto.RandomBytes(crypto.SessionKeySourceSize)
	if err != nil {
		return nil, err
	}

	srvHMAC := crypto.ComputeAuthSrvHMAC(authKey[:], srvNonce, dkNonce, skNonce)
	wrappedSessionKey, err := crypto.WrapSessionKey(authKey[:], localSessionKey)
	if err != nil {
		return nil, err
	}

	reqBody := AuthCDFRequestBody{
		SrvNonce:              base64.StdEncoding.EncodeToString(srvNonce),
		SkNonce:               base64.StdEncoding.EncodeToString(skNonce),
		DkNonce:               base64.StdEncoding.EncodeToString(dkNonce),
		SrvHMAC:               base64.StdEncoding.EncodeToString(srvHMAC),
		IsEnrollRequest:       isEnroll,
		IsForUnlock:           false,
		UnlockMethod:          0,
		GearMACAddress:        "",
		SessionKey:            base64.StdEncoding.EncodeToString(wrappedSessionKey),
		IsChangeMethodRequest: isChangeMethod,
	}
	reqEnv, err := NewRequestEnvelope("AuthCDF", reqBody, c.Local.DeviceID, c.Local.BluetoothMAC, c.Local.DeviceName)
	if err != nil {
		return nil, err
	}
	c.log().Info("auth: sending AuthCDF (0x0178)", "isEnroll", isEnroll, "isChangeMethod", isChangeMethod)
	if err := WriteFrame(conn, SubTagAuthenticationRequest, reqEnv); err != nil {
		return nil, fmt.Errorf("auth: send AuthCDF: %w", err)
	}

	frame, respEnv, err := readResponseEnvelope(conn)
	if err != nil {
		return nil, fmt.Errorf("auth: read AuthCDFResponse: %w", err)
	}
	c.log().Info("auth: received AuthCDFResponse", "subTag", fmt.Sprintf("0x%02x", frame.SubTag), "statusCode", respEnv.StatusCode, "version", respEnv.Version)
	if frame.SubTag != SubTagAuthenticationResponse {
		return nil, fmt.Errorf("auth: expected AuthCDFResponse (0x79), got 0x%02x", frame.SubTag)
	}
	if respEnv.StatusCode != StatusSuccess && respEnv.StatusCode != StatusPinConfirmed {
		return nil, fmt.Errorf("auth: AuthCDFResponse status %d", respEnv.StatusCode)
	}

	var respBody AuthCDFResponseBody
	if err := respEnv.UnmarshalBody(&respBody); err != nil {
		return nil, err
	}
	if respBody.ErrorCode != 0 {
		return nil, fmt.Errorf("auth: AuthCDFResponse errorCode %d", respBody.ErrorCode)
	}

	dkHMAC, err := DecodeBase64Field(respBody.DkHMAC)
	if err != nil {
		return nil, fmt.Errorf("auth: decode dkHMAC: %w", err)
	}
	skHMAC, err := DecodeBase64Field(respBody.SkHMAC)
	if err != nil {
		return nil, fmt.Errorf("auth: decode skHMAC: %w", err)
	}
	if !crypto.VerifyAuthSkHMAC(authKey[:], dkHMAC, skNonce, skHMAC) {
		return nil, ErrSkHMACMismatch
	}

	remoteWrapped, err := DecodeBase64Field(respBody.SessionKey)
	if err != nil {
		return nil, fmt.Errorf("auth: decode wrapped sessionKey: %w", err)
	}
	remoteSessionKey, err := crypto.UnwrapSessionKey(authKey[:], remoteWrapped)
	if err != nil {
		return nil, err
	}

	finalSlice := crypto.DeriveFinalSessionKey(remoteSessionKey, localSessionKey)
	var finalKey [32]byte
	copy(finalKey[:], finalSlice)

	ver := respEnv.Version
	if ver <= 0 {
		ver = ProtocolVersion
	}
	return &AuthResult{
		DeviceID:        strings.ToUpper(respEnv.DeviceID),
		DeviceName:      respEnv.DeviceName,
		DeviceType:      respEnv.DeviceType,
		MACAddress:      strings.ToUpper(respEnv.MACAddress),
		ProtocolVersion: ver,
		NotiWiFiPort:    respBody.NotiWiFiPortNum,
		AuthKey:         authKey,
		FinalSessionKey: finalKey,
	}, nil
}

func (c *Client) exchangePinConfirmation(ctx context.Context, conn net.Conn, pin, remoteName string, onPin PinConfirmFunc) error {
	_ = conn.SetDeadline(time.Now().Add(c.stepTimeout()))

	pinCtx, cancelPin := context.WithCancel(ctx)
	defer cancelPin()

	var (
		writeMu  sync.Mutex
		remoteCh = make(chan error, 1)
		localCh  = make(chan error, 1)
	)

	sendConfirm := func(res ConfirmPinResult, status StatusCode) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		env, err := NewPinConfirmEnvelope(res, status, c.Local.DeviceID, c.Local.BluetoothMAC, c.Local.DeviceName)
		if err != nil {
			return err
		}
		return WriteFrame(conn, SubTagPinConfirmResponse, env)
	}

	// Read phone's 0x0177 confirmation concurrently so phone cancel immediately aborts local prompt.
	go func() {
		frame, env, err := readResponseEnvelope(conn)
		if err != nil {
			remoteCh <- fmt.Errorf("auth: waiting for phone PIN confirmation: %w", err)
			return
		}
		if frame.SubTag != SubTagPinConfirmResponse {
			remoteCh <- fmt.Errorf("auth: expected PinConfirmResponse (0x77), got 0x%02x", frame.SubTag)
			return
		}
		var body PinConfirmBody
		if err := env.UnmarshalBody(&body); err != nil {
			remoteCh <- err
			return
		}
		if env.StatusCode != StatusPinConfirmed || body.ConfirmPinResult != ConfirmPinOK {
			remoteCh <- fmt.Errorf("%w: phone status=%d result=%d", ErrPinRejected, env.StatusCode, body.ConfirmPinResult)
			return
		}
		remoteCh <- nil
	}()

	// Run local PIN confirmation callback concurrently.
	go func() {
		accepted := true
		if onPin != nil {
			var err error
			accepted, err = onPin(pinCtx, pin, remoteName)
			if err != nil {
				_ = sendConfirm(ConfirmPinUserCanceled, StatusPinCanceled)
				localCh <- err
				return
			}
		}
		if !accepted {
			_ = sendConfirm(ConfirmPinUserCanceled, StatusPinCanceled)
			localCh <- ErrPinRejected
			return
		}
		if err := sendConfirm(ConfirmPinOK, StatusPinConfirmed); err != nil {
			localCh <- fmt.Errorf("auth: send PinConfirmResponse: %w", err)
			return
		}
		localCh <- nil
	}()

	var localDone, remoteDone bool
	for !localDone || !remoteDone {
		select {
		case err := <-localCh:
			localDone = true
			if err != nil {
				cancelPin()
				_ = conn.SetDeadline(time.Now())
				return err
			}
		case err := <-remoteCh:
			remoteDone = true
			if err != nil {
				cancelPin()
				return err
			}
		case <-ctx.Done():
			_ = sendConfirm(ConfirmPinUserCanceled, StatusPinCanceled)
			_ = conn.SetDeadline(time.Now())
			return ctx.Err()
		}
	}
	return nil
}

func readResponseEnvelope(conn net.Conn) (*RawFrame, *ResponseEnvelope, error) {
	frame, err := ReadFrame(conn)
	if err != nil {
		return nil, nil, err
	}
	if frame.Tag != TagCDF {
		return nil, nil, fmt.Errorf("auth: unexpected frame tag 0x%02x", frame.Tag)
	}
	var env ResponseEnvelope
	if err := json.Unmarshal(frame.Payload, &env); err != nil {
		return nil, nil, fmt.Errorf("auth: parse response JSON: %w", err)
	}
	return frame, &env, nil
}

func (c *Client) dialTimeout() time.Duration {
	if c.DialTimeout > 0 {
		return c.DialTimeout
	}
	return 10 * time.Second
}

func (c *Client) stepTimeout() time.Duration {
	if c.StepTimeout > 0 {
		return c.StepTimeout
	}
	return 60 * time.Second
}

func watchContextDeadline(ctx context.Context, conn net.Conn) func() {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	return func() { close(done) }
}
