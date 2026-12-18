package tapo

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Sentinel errors for KLAP authentication outcomes.
var (
	// ErrAuthFailure indicates the plug rejected authentication (credentials or
	// third-party compatibility), as opposed to a transient network error.
	ErrAuthFailure = errors.New("tapo authentication failed")
	// ErrCredentialMismatch indicates the device responded to handshake1 but
	// none of the local credential candidates matched (wrong password/email).
	ErrCredentialMismatch = errors.New("tapo credential mismatch")
)

const terminalUUID = "00-00-00-00-00-00"

// EnergyUsage is the parsed get_energy_usage result (SI units, not milli-units).
type EnergyUsage struct {
	CurrentPowerW float64
	VoltageV      float64
	CurrentA      float64
	TodayEnergyWh float64
	Raw           map[string]any
}

// LocalClient talks to a Tapo P110 over KLAP on the LAN.
type LocalClient struct {
	protocol *KlapProtocol
	email    string
	password string
	deviceIP string
}

// NewLocalClient creates a client that uses the given HTTP client for all plug traffic.
func NewLocalClient(httpClient *http.Client) *LocalClient {
	return &LocalClient{protocol: NewKlapProtocol(httpClient)}
}

// Connect authenticates to the plug at deviceIP.
func (c *LocalClient) Connect(deviceIP, username, password string, quiet bool) error {
	c.deviceIP = deviceIP
	c.email = username
	c.password = password
	return c.protocol.Login(deviceIP, username, password, quiet)
}

// GetEnergyUsage calls get_energy_usage and converts milli-units to SI.
func (c *LocalClient) GetEnergyUsage() (*EnergyUsage, error) {
	req := map[string]any{
		"method":           "get_energy_usage",
		"requestTimeMilis": time.Now().UnixMilli(),
		"terminalUUID":     terminalUUID,
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	respBytes, err := c.protocol.ExecuteRequest(body)
	if err != nil {
		return nil, err
	}

	var resp struct {
		ErrorCode int            `json:"error_code"`
		Msg       string         `json:"msg"`
		Result    map[string]any `json:"result"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return nil, fmt.Errorf("decode energy response: %w", err)
	}
	if resp.ErrorCode != 0 {
		msg := resp.Msg
		if msg == "" {
			msg = "Unknown error"
		}
		return nil, fmt.Errorf("get_energy_usage error: %s", msg)
	}

	return parseEnergyResult(resp.Result), nil
}

func parseEnergyResult(result map[string]any) *EnergyUsage {
	eu := &EnergyUsage{Raw: result}
	if result == nil {
		return eu
	}
	eu.CurrentPowerW = num(result, "current_power") / 1000
	if v, ok := result["voltage_mv"]; ok {
		eu.VoltageV = asFloat(v) / 1000
	}
	if v, ok := result["current_ma"]; ok {
		eu.CurrentA = asFloat(v) / 1000
	}
	if v, ok := result["today_energy"]; ok {
		eu.TodayEnergyWh = asFloat(v)
	} else if v, ok := result["today_energy_wh"]; ok {
		eu.TodayEnergyWh = asFloat(v)
	}
	return eu
}

func num(m map[string]any, key string) float64 {
	v, ok := m[key]
	if !ok {
		return 0
	}
	return asFloat(v)
}

func asFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case json.Number:
		f, _ := t.Float64()
		return f
	default:
		return 0
	}
}

// IsSessionError reports whether err indicates a need to re-authenticate.
func IsSessionError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "Session timeout") || strings.Contains(msg, "re-authenticate")
}

// IsAuthFailure reports whether err is a KLAP authentication failure (wrong
// credentials or third-party compatibility), not a transient network/EOF error.
func IsAuthFailure(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrAuthFailure) || errors.Is(err, ErrCredentialMismatch)
}

// IsCredentialMismatch reports whether err specifically means the plug
// responded but the configured email/password did not match.
func IsCredentialMismatch(err error) bool {
	return errors.Is(err, ErrCredentialMismatch)
}

// IsTransientNetworkError reports whether err looks like a transient
// connectivity problem (timeout, EOF, connection refused, DNS, etc.).
func IsTransientNetworkError(err error) bool {
	if err == nil || IsAuthFailure(err) || IsSessionError(err) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"i/o timeout",
		"client.timeout",
		"connection refused",
		"connection reset",
		"network is unreachable",
		"no such host",
		"unexpected eof",
		"broken pipe",
		"tls handshake timeout",
		"temporary failure",
		"handshake1 request:",
		"handshake2 request:",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	// Plain "eof" as a standalone network signal (avoid matching unrelated text).
	if strings.Contains(msg, "eof") {
		return true
	}
	return false
}
