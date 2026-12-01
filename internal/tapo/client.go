package tapo

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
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
