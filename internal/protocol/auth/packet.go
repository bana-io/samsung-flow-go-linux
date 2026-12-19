package auth

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	TagFido uint8 = 0x00
	TagCDF  uint8 = 0x01

	SubTagRegistrationRequest        uint8 = 0x75 // 117 -> 0x0175 ("RegisterCDF")
	SubTagRegistrationResponse       uint8 = 0x76 // 118 -> 0x0176 (Legacy < v15 reply)
	SubTagPinConfirmResponse         uint8 = 0x77 // 119 -> 0x0177 (Bidirectional PIN confirm)
	SubTagAuthenticationRequest      uint8 = 0x78 // 120 -> 0x0178 ("AuthCDF")
	SubTagAuthenticationResponse     uint8 = 0x79 // 121 -> 0x0179 ("AuthCDFResponse")
	SubTagUnlockStatesRequest        uint8 = 0x7A // 122 -> 0x017A
	SubTagLoopConnectionAcceptance   uint8 = 0x7B // 123 -> 0x017B
	SubTagRegistrationPublicResponse uint8 = 0x81 // 129 -> 0x0181 (v15 step 1 reply)
	SubTagRegistrationNonceRequest   uint8 = 0x82 // 130 -> 0x0182 ("RegisterNonce", v15 step 2)
	SubTagRegistrationNonceResponse  uint8 = 0x83 // 131 -> 0x0183 (v15 step 2 reply)

	ProtocolVersion        = 15
	MinSupportedVersion    = 9
	SecureSecretVersion    = 15
	PCDescription          = "windows"
	PCDeviceType           = 3
	ManufacturerNonSamsung = 2
	RFCOMMPhoneTriggerUUID = "2c6a4fd9-c020-485d-9910-78a28d885932"
	RFCOMMPcTriggerUUID    = "BD3C76F3-8572-4687-B392-0FE5BDEFE643"
	RFCOMMNotificationUUID = "B0D85563-4A77-495A-AF8D-87FB0FDA9FCF"
	MaxAuthPayloadLength   = 65535
)

// StatusCode matches Samsung.SamsungFlow.Authentication.StatusCode.
type StatusCode int

const (
	StatusPinConfirmed            StatusCode = 0
	StatusPinCanceled             StatusCode = 1
	StatusSuccess                 StatusCode = 7200
	StatusUnknown                 StatusCode = 7201
	StatusAccessDenied            StatusCode = 7202
	StatusUserNotEnrolled         StatusCode = 7203
	StatusSimpleModeEnabled       StatusCode = 7204
	StatusUserCanceled            StatusCode = 7205
	StatusCmdNotSupported         StatusCode = 7206
	StatusDeviceNotSecured        StatusCode = 7207
	StatusFingerNotRegistered     StatusCode = 7208
	StatusMaximumDeviceRegistered StatusCode = 7209
)

// ConfirmPinResult matches ConfirmPinResultType.
type ConfirmPinResult int32

const (
	ConfirmPinOK              ConfirmPinResult = 0
	ConfirmPinUnknown         ConfirmPinResult = -2147483647
	ConfirmPinUserCanceled    ConfirmPinResult = -2147483646
	ConfirmPinTimeout         ConfirmPinResult = -2147483645
	ConfirmPinChallengeFailed ConfirmPinResult = -2147483644
)

// RawFrame represents a framed packet on the Auth TCP/RFCOMM channel:
//
//	u8 Tag (0x01) | u8 SubTag | u16be Length | UTF-8 JSON
type RawFrame struct {
	Tag     uint8
	SubTag  uint8
	Payload []byte
}

// EncodeFrame serializes an Auth channel packet with its 4-byte header.
func EncodeFrame(subTag uint8, jsonPayload []byte) ([]byte, error) {
	if len(jsonPayload) > MaxAuthPayloadLength {
		return nil, fmt.Errorf("auth: payload too large (%d bytes)", len(jsonPayload))
	}
	out := make([]byte, 4+len(jsonPayload))
	out[0] = TagCDF
	out[1] = subTag
	binary.BigEndian.PutUint16(out[2:4], uint16(len(jsonPayload)))
	copy(out[4:], jsonPayload)
	return out, nil
}

// WriteFrame encodes and writes an Auth channel frame to w.
func WriteFrame(w io.Writer, subTag uint8, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw, err := EncodeFrame(subTag, payload)
	if err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

// ReadFrame reads the next Auth channel frame from r, transparently skipping any 2-byte
// keepalive sentinels (0xFF 0xFE or 0xFF 0xFD) that precede the 4-byte frame header.
func ReadFrame(r io.Reader) (*RawFrame, error) {
	var firstTwo [2]byte
	for {
		if _, err := io.ReadFull(r, firstTwo[:]); err != nil {
			return nil, err
		}
		if firstTwo[0] == 0xFF && (firstTwo[1] == 0xFE || firstTwo[1] == 0xFD) {
			continue
		}
		break
	}
	var lenBytes [2]byte
	if _, err := io.ReadFull(r, lenBytes[:]); err != nil {
		return nil, err
	}
	payloadLen := int(binary.BigEndian.Uint16(lenBytes[:]))
	if payloadLen == 0 {
		return nil, errors.New("auth: empty JSON frame")
	}
	payload := make([]byte, payloadLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return &RawFrame{
		Tag:     firstTwo[0],
		SubTag:  firstTwo[1],
		Payload: payload,
	}, nil
}

// RequestEnvelope is the outer JSON object sent by PC on 0x0175, 0x0182, and 0x0178.
// Note: Body is a JSON-encoded string containing the serialized inner body struct.
type RequestEnvelope struct {
	Op          string `json:"op"`
	Body        string `json:"body"`
	Description string `json:"description"`
	Version     int    `json:"VERSION"`
	DeviceID    string `json:"deviceID"`
	MACAddress  string `json:"MACAddress"`
	DeviceName  string `json:"deviceName"`
	DeviceType  int    `json:"deviceType"`
}

// NewRequestEnvelope marshals innerBody as a JSON string into a RequestEnvelope.
func NewRequestEnvelope(op string, innerBody any, deviceID, macAddr, deviceName string) (*RequestEnvelope, error) {
	bodyBytes, err := json.Marshal(innerBody)
	if err != nil {
		return nil, err
	}
	if macAddr == "" {
		macAddr = "00:00:00:00:00:00"
	}
	return &RequestEnvelope{
		Op:          op,
		Body:        string(bodyBytes),
		Description: PCDescription,
		Version:     ProtocolVersion,
		DeviceID:    deviceID,
		MACAddress:  macAddr,
		DeviceName:  deviceName,
		DeviceType:  PCDeviceType,
	}, nil
}

// ResponseEnvelope represents both incoming Phone responses (0x0176, 0x0181, 0x0183, 0x0177, 0x0179)
// and outgoing PC PinConfirmResponse packets (0x0177).
// BodyRaw accepts either a stringified JSON string ("{...}") or an inline JSON object ({...}).
type ResponseEnvelope struct {
	Op         string          `json:"op,omitempty"`
	BodyRaw    json.RawMessage `json:"body"`
	StatusCode StatusCode      `json:"statusCode"`
	Version    int             `json:"VERSION"`
	DeviceID   string          `json:"deviceID"`
	MACAddress string          `json:"MACAddress"`
	DeviceName string          `json:"deviceName"`
	DeviceType int             `json:"deviceType,omitempty"`
}

// NewPinConfirmEnvelope creates an outgoing 0x0177 PinConfirmResponse packet.
func NewPinConfirmEnvelope(result ConfirmPinResult, status StatusCode, deviceID, macAddr, deviceName string) (*ResponseEnvelope, error) {
	inner, err := json.Marshal(PinConfirmBody{ConfirmPinResult: result})
	if err != nil {
		return nil, err
	}
	strBody, err := json.Marshal(string(inner))
	if err != nil {
		return nil, err
	}
	if macAddr == "" {
		macAddr = "00:00:00:00:00:00"
	}
	return &ResponseEnvelope{
		BodyRaw:    strBody,
		StatusCode: status,
		Version:    ProtocolVersion,
		DeviceID:   deviceID,
		MACAddress: macAddr,
		DeviceName: deviceName,
	}, nil
}

// UnmarshalBody decodes BodyRaw into dst whether BodyRaw was serialized as a JSON string or inline JSON object.
func (r *ResponseEnvelope) UnmarshalBody(dst any) error {
	if len(r.BodyRaw) == 0 {
		return errors.New("auth: empty response body")
	}
	trimmed := strings.TrimSpace(string(r.BodyRaw))
	if strings.HasPrefix(trimmed, `"`) {
		var innerJSON string
		if err := json.Unmarshal(r.BodyRaw, &innerJSON); err != nil {
			return fmt.Errorf("auth: unquote stringified body: %w", err)
		}
		return json.Unmarshal([]byte(innerJSON), dst)
	}
	return json.Unmarshal(r.BodyRaw, dst)
}

// RegisterRequestBody is the inner body for 0x0175 ("RegisterCDF") and 0x0182 ("RegisterNonce").
type RegisterRequestBody struct {
	PublicKey        string `json:"publicKey"`
	Challenge        string `json:"challenge"`
	RFCOMMServiceID  string `json:"rfcommServiceId"`
	ManufacturerType int    `json:"manufacturerType"`
	IsPinAvailable   bool   `json:"isPinAvailable"`
	DeviceName       string `json:"deviceName"`
}

// RegisterResponseBody is the inner body for 0x0176, 0x0181, and 0x0183.
type RegisterResponseBody struct {
	PublicKey string `json:"publicKey"`
	Challenge string `json:"challenge"`
}

// PinConfirmBody is the inner body for 0x0177 PinConfirmResponse.
type PinConfirmBody struct {
	ConfirmPinResult ConfirmPinResult `json:"confirmPinResult"`
}

// AuthCDFRequestBody is the inner body for 0x0178 ("AuthCDF").
type AuthCDFRequestBody struct {
	SrvNonce              string `json:"srvNonce"`
	SkNonce               string `json:"skNonce"`
	DkNonce               string `json:"dkNonce"`
	SrvHMAC               string `json:"srvHMAC"`
	IsEnrollRequest       bool   `json:"isEnrollRequest"`
	IsForUnlock           bool   `json:"isForUnlock"`
	UnlockMethod          int    `json:"unlockMethod"`
	GearMACAddress        string `json:"gearMACAddress"`
	SessionKey            string `json:"sessionKey"`
	IsChangeMethodRequest bool   `json:"isChangeMethodRequest"`
}

// AuthCDFResponseBody is the inner body for 0x0179 ("AuthCDFResponse").
type AuthCDFResponseBody struct {
	DkHMAC          string `json:"dkHMAC"`
	SkHMAC          string `json:"skHMAC"`
	SessionKey      string `json:"sessionKey"`
	ErrorCode       int    `json:"errorCode"`
	IsEnrollRequest bool   `json:"isEnrollRequest"`
	NotiWiFiPortNum int    `json:"notiWiFiPortNum"`
}

// DecodeBase64Field decodes a Base64 field from Android/Windows JSON, trimming any trailing \r or \n
// added by android.util.Base64.DEFAULT.
func DecodeBase64Field(s string) ([]byte, error) {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	return base64.StdEncoding.DecodeString(cleaned)
}
