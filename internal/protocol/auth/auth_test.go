package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/bana-io/samsung-flow-go-linux/internal/crypto"
	"github.com/bana-io/samsung-flow-go-linux/internal/identity"
)

type mockPhoneState struct {
	version       int
	deviceID      string
	deviceName    string
	macAddr       string
	notiPort      int
	dk            [32]byte
	sk            [32]byte
	calculatedPIN string
	sessionKey    [32]byte
}

func sendPhoneResponse(conn net.Conn, subTag uint8, op string, status StatusCode, version int, devID, devName, mac string, body any) error {
	inner, err := json.Marshal(body)
	if err != nil {
		return err
	}
	strBody, err := json.Marshal(string(inner))
	if err != nil {
		return err
	}
	env := ResponseEnvelope{
		Op:         op,
		BodyRaw:    strBody,
		StatusCode: status,
		Version:    version,
		DeviceID:   devID,
		MACAddress: mac,
		DeviceName: devName,
		DeviceType: 1,
	}
	return WriteFrame(conn, subTag, env)
}

func handlePhoneAuthCDF(t *testing.T, conn net.Conn, st *mockPhoneState) {
	t.Helper()
	frame, err := ReadFrame(conn)
	if err != nil {
		t.Errorf("phone read AuthCDF: %v", err)
		return
	}
	if frame.SubTag != SubTagAuthenticationRequest {
		t.Errorf("expected AuthCDF (0x78), got 0x%02x", frame.SubTag)
		return
	}
	var reqEnv RequestEnvelope
	if err := json.Unmarshal(frame.Payload, &reqEnv); err != nil {
		t.Errorf("unmarshal AuthCDF env: %v", err)
		return
	}
	var reqBody AuthCDFRequestBody
	if err := json.Unmarshal([]byte(reqEnv.Body), &reqBody); err != nil {
		t.Errorf("unmarshal AuthCDF body: %v", err)
		return
	}

	srvNonce, _ := DecodeBase64Field(reqBody.SrvNonce)
	skNonce, _ := DecodeBase64Field(reqBody.SkNonce)
	dkNonce, _ := DecodeBase64Field(reqBody.DkNonce)
	srvHMAC, _ := DecodeBase64Field(reqBody.SrvHMAC)
	wrappedPCKey, _ := DecodeBase64Field(reqBody.SessionKey)

	expectedSrvHMAC := crypto.ComputeAuthSrvHMAC(st.sk[:], srvNonce, dkNonce, skNonce)
	if !bytes.Equal(srvHMAC, expectedSrvHMAC) {
		t.Errorf("phone srvHMAC mismatch")
		return
	}

	pcSessionKey, err := crypto.UnwrapSessionKey(st.sk[:], wrappedPCKey)
	if err != nil {
		t.Errorf("phone unwrap PC sessionKey: %v", err)
		return
	}

	phoneSessionKey, _ := crypto.RandomBytes(32)
	wrappedPhoneKey, _ := crypto.WrapSessionKey(st.sk[:], phoneSessionKey)

	dkHMAC := crypto.HMACSHA256(st.dk[:], srvHMAC, dkNonce)
	skHMAC := crypto.HMACSHA256(st.sk[:], dkHMAC, skNonce)

	// Derive final session key on phone side: HMAC-SHA256(key=phoneSessionKey, data=pcSessionKey)
	copy(st.sessionKey[:], crypto.DeriveFinalSessionKey(phoneSessionKey, pcSessionKey))

	// Deliberately append "\n" like android.util.Base64.DEFAULT!
	respBody := AuthCDFResponseBody{
		DkHMAC:          base64.StdEncoding.EncodeToString(dkHMAC) + "\n",
		SkHMAC:          base64.StdEncoding.EncodeToString(skHMAC) + "\n",
		SessionKey:      base64.StdEncoding.EncodeToString(wrappedPhoneKey) + "\n",
		ErrorCode:       0,
		IsEnrollRequest: reqBody.IsEnrollRequest,
		NotiWiFiPortNum: st.notiPort,
	}
	// Prepend a 2-byte keepalive sentinel before the response frame to verify ReadFrame stripping!
	_, _ = conn.Write([]byte{0xFF, 0xFD})
	if err := sendPhoneResponse(conn, SubTagAuthenticationResponse, "AuthCDFResponse", StatusSuccess, st.version, st.deviceID, st.deviceName, st.macAddr, respBody); err != nil {
		t.Errorf("phone send AuthCDFResponse: %v", err)
	}
}

func TestPairV15AndReconnect(t *testing.T) {
	phone := &mockPhoneState{
		version:    15,
		deviceID:   "1234ABCD",
		deviceName: "Galaxy S25 Ultra",
		macAddr:    "AA:BB:CC:DD:EE:01",
		notiPort:   42269,
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	doneServer := make(chan struct{})
	go func() {
		defer close(doneServer)
		// Connection 1: v15 Pairing + Enrollment AuthCDF
		c1, aErr := ln.Accept()
		if aErr != nil {
			return
		}
		defer c1.Close()

		f1, rErr := ReadFrame(c1)
		if rErr != nil || f1.SubTag != SubTagRegistrationRequest {
			t.Errorf("expected RegisterCDF, got err=%v", rErr)
			return
		}
		var req1 RequestEnvelope
		_ = json.Unmarshal(f1.Payload, &req1)
		var body1 RegisterRequestBody
		_ = json.Unmarshal([]byte(req1.Body), &body1)
		pcPubDER, _ := DecodeBase64Field(body1.PublicKey)
		pcPub, _ := crypto.ParseP256SPKIPublicKey(pcPubDER)

		phoneKP, _ := crypto.GenerateP256KeyPair()
		remoteNonce, _ := crypto.RandomBytes(32)
		confirmation := crypto.ComputeV15Confirmation(remoteNonce, phoneKP.PublicKeyDER, pcPubDER)

		_ = sendPhoneResponse(c1, SubTagRegistrationPublicResponse, "", StatusSuccess, 15, phone.deviceID, phone.deviceName, phone.macAddr, RegisterResponseBody{
			PublicKey: base64.StdEncoding.EncodeToString(phoneKP.PublicKeyDER) + "\n",
			Challenge: base64.StdEncoding.EncodeToString(confirmation) + "\n",
		})

		f2, rErr := ReadFrame(c1)
		if rErr != nil || f2.SubTag != SubTagRegistrationNonceRequest {
			t.Errorf("expected RegisterNonce, got err=%v", rErr)
			return
		}
		var req2 RequestEnvelope
		_ = json.Unmarshal(f2.Payload, &req2)
		var body2 RegisterRequestBody
		_ = json.Unmarshal([]byte(req2.Body), &body2)
		pcChallenge2, _ := DecodeBase64Field(body2.Challenge)

		_ = sendPhoneResponse(c1, SubTagRegistrationNonceResponse, "", StatusSuccess, 15, phone.deviceID, phone.deviceName, phone.macAddr, RegisterResponseBody{
			PublicKey: "",
			Challenge: base64.StdEncoding.EncodeToString(remoteNonce) + "\n",
		})

		phone.calculatedPIN = crypto.ComputeV15PIN(pcChallenge2, pcPubDER, phoneKP.PublicKeyDER, remoteNonce)

		// Send phone PIN confirmation and read PC PIN confirmation
		_ = sendPhoneResponse(c1, SubTagPinConfirmResponse, "", StatusPinConfirmed, 15, phone.deviceID, phone.deviceName, phone.macAddr, PinConfirmBody{
			ConfirmPinResult: ConfirmPinOK,
		})
		fPin, rErr := ReadFrame(c1)
		if rErr != nil || fPin.SubTag != SubTagPinConfirmResponse {
			t.Errorf("expected PC PinConfirmResponse, got err=%v", rErr)
			return
		}

		secret, _ := phoneKP.ComputeSharedSecret(pcPub)
		phone.dk, phone.sk = crypto.DeriveDeviceAndAuthKeys(secret)

		handlePhoneAuthCDF(t, c1, phone)

		// Connection 2: Reconnection AuthCDF (isEnrollRequest = false)
		c2, aErr := ln.Accept()
		if aErr != nil {
			return
		}
		defer c2.Close()
		handlePhoneAuthCDF(t, c2, phone)
	}()

	client := NewClient(identity.LocalIdentity{
		DeviceID:     "CAFE1234",
		DeviceName:   "LINUX-DESKTOP",
		BluetoothMAC: "11:22:33:44:55:66",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var pcObservedPIN string
	res1, err := client.Pair(ctx, ln.Addr().String(), func(_ context.Context, pin, remoteName string) (bool, error) {
		pcObservedPIN = pin
		if remoteName != "Galaxy S25 Ultra" {
			t.Errorf("unexpected remoteName %q", remoteName)
		}
		return true, nil
	})
	if err != nil {
		t.Fatalf("Pair v15 failed: %v", err)
	}
	if pcObservedPIN == "" || pcObservedPIN != phone.calculatedPIN {
		t.Fatalf("PIN mismatch: PC=%q Phone=%q", pcObservedPIN, phone.calculatedPIN)
	}
	if res1.FinalSessionKey != phone.sessionKey {
		t.Fatal("v15 enrollment FinalSessionKey mismatch between PC and Phone")
	}
	if res1.NotiWiFiPort != 42269 {
		t.Fatalf("expected NotiWiFiPort 42269, got %d", res1.NotiWiFiPort)
	}

	// Test subsequent reconnection with persisted AuthKey
	res2, err := client.Authenticate(ctx, ln.Addr().String(), res1.AuthKey, false)
	if err != nil {
		t.Fatalf("Reconnect Authenticate failed: %v", err)
	}
	<-doneServer
	if res2.FinalSessionKey != phone.sessionKey {
		t.Fatal("reconnection FinalSessionKey mismatch between PC and Phone")
	}
}

func TestPairLegacyV13AndDowngradeProtection(t *testing.T) {
	// Part 1: Verify downgrade protection rejects SubTag 0x76 when VERSION >= 15
	cPC, cPhone := net.Pipe()
	go func() {
		defer cPhone.Close()
		_, _ = ReadFrame(cPhone)
		_ = sendPhoneResponse(cPhone, SubTagRegistrationResponse, "", StatusSuccess, 15, "AABB1122", "Phone", "00:11:22:33:44:55", RegisterResponseBody{})
	}()
	client := NewClient(identity.LocalIdentity{DeviceID: "CAFE1234", DeviceName: "LINUX"})
	_, err := client.PairConn(context.Background(), cPC, nil)
	_ = cPC.Close()
	if !errors.Is(err, ErrWrongRegistrationOrder) {
		t.Fatalf("expected ErrWrongRegistrationOrder, got %v", err)
	}

	// Part 2: Verify legitimate v13 legacy phone succeeds
	phone := &mockPhoneState{
		version:    13,
		deviceID:   "99887766",
		deviceName: "Galaxy S21",
		macAddr:    "AA:BB:CC:00:11:22",
		notiPort:   45922,
	}
	cPC2, cPhone2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cPhone2.Close()

		f1, _ := ReadFrame(cPhone2)
		var req1 RequestEnvelope
		_ = json.Unmarshal(f1.Payload, &req1)
		var body1 RegisterRequestBody
		_ = json.Unmarshal([]byte(req1.Body), &body1)
		pcPubDER, _ := DecodeBase64Field(body1.PublicKey)
		pcChallenge1, _ := DecodeBase64Field(body1.Challenge)
		pcPub, _ := crypto.ParseP256SPKIPublicKey(pcPubDER)

		phoneKP, _ := crypto.GenerateP256KeyPair()
		secret, _ := phoneKP.ComputeSharedSecret(pcPub)
		phone.calculatedPIN = crypto.CalculatePIN(secret)
		phone.dk, phone.sk = crypto.DeriveDeviceAndAuthKeys(secret)
		mac := crypto.HMACSHA256(secret, pcChallenge1)

		_ = sendPhoneResponse(cPhone2, SubTagRegistrationResponse, "", StatusSuccess, 13, phone.deviceID, phone.deviceName, phone.macAddr, RegisterResponseBody{
			PublicKey: base64.StdEncoding.EncodeToString(phoneKP.PublicKeyDER),
			Challenge: base64.StdEncoding.EncodeToString(mac),
		})

		_ = sendPhoneResponse(cPhone2, SubTagPinConfirmResponse, "", StatusPinConfirmed, 13, phone.deviceID, phone.deviceName, phone.macAddr, PinConfirmBody{ConfirmPinResult: ConfirmPinOK})
		_, _ = ReadFrame(cPhone2)

		handlePhoneAuthCDF(t, cPhone2, phone)
	}()

	var legacyPIN string
	res, err := client.PairConn(context.Background(), cPC2, func(_ context.Context, pin, _ string) (bool, error) {
		legacyPIN = pin
		return true, nil
	})
	_ = cPC2.Close()
	<-done
	if err != nil {
		t.Fatalf("legacy v13 PairConn failed: %v", err)
	}
	if legacyPIN != phone.calculatedPIN || res.FinalSessionKey != phone.sessionKey {
		t.Fatalf("legacy v13 mismatch: PIN %q vs %q", legacyPIN, phone.calculatedPIN)
	}
}
