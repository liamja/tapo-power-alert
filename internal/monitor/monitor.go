package monitor

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/liamja/tapo-power-alert/internal/config"
	"github.com/liamja/tapo-power-alert/internal/dryer"
	"github.com/liamja/tapo-power-alert/internal/notify"
	"github.com/liamja/tapo-power-alert/internal/tapo"
)

// DeviceStatus mirrors the /status JSON from server.js.
type DeviceStatus struct {
	Success      bool    `json:"success"`
	DeviceOnline bool    `json:"deviceOnline"`
	Power        float64 `json:"power"`
	Voltage      float64 `json:"voltage,omitempty"`
	Current      float64 `json:"current,omitempty"`
	TotalEnergy  float64 `json:"totalEnergy,omitempty"`
	Error        string  `json:"error,omitempty"`
	Timestamp    string  `json:"timestamp"`
}

// CheckResult mirrors the /check JSON from server.js.
type CheckResult struct {
	Success                 bool           `json:"success"`
	Error                   string         `json:"error,omitempty"`
	CurrentPower            float64        `json:"currentPower,omitempty"`
	WasRunning              bool           `json:"wasRunning,omitempty"`
	IsRunning               bool           `json:"isRunning,omitempty"`
	IsHeating               bool           `json:"isHeating,omitempty"`
	IsOff                   bool           `json:"isOff,omitempty"`
	IsCooling               bool           `json:"isCooling,omitempty"`
	IsFinishedReading       bool           `json:"isFinishedReading,omitempty"`
	HasSeenHeatingThisCycle bool           `json:"hasSeenHeatingThisCycle,omitempty"`
	ConsecutiveLowReadings  int            `json:"consecutiveLowReadings,omitempty"`
	NotificationSent        bool           `json:"notificationSent,omitempty"`
	NotificationResult      *notify.Result `json:"notificationResult,omitempty"`
	Timestamp               string         `json:"timestamp"`
}

// Monitor owns the Tapo client, dryer state machine, and notification sender.
type Monitor struct {
	cfg        *config.Config
	httpClient *http.Client
	state      *dryer.State
	notifier   *notify.Sender

	mu         sync.Mutex
	tapoClient *tapo.LocalClient
}

// New creates a Monitor.
func New(cfg *config.Config, httpClient *http.Client) *Monitor {
	return &Monitor{
		cfg:        cfg,
		httpClient: httpClient,
		state:      dryer.NewState(),
		notifier:   notify.NewSender(cfg, httpClient),
	}
}

// State returns a snapshot of the dryer state machine.
func (m *Monitor) State() dryer.Snapshot {
	return m.state.Snapshot()
}

// ResetState clears the dryer state machine.
func (m *Monitor) ResetState() {
	m.state.Reset()
	log.Printf("🔄 State reset")
}

func (m *Monitor) thresholds() dryer.Thresholds {
	return dryer.Thresholds{
		RunningThreshold: m.cfg.RunningThreshold,
		HeatingThreshold: m.cfg.HeatingThreshold,
		OffThreshold:     m.cfg.OffThreshold,
		CoolingThreshold: m.cfg.CoolingThreshold,
		CooldownReadings: m.cfg.CooldownReadings,
		RearmReadings:    m.cfg.RearmReadings,
	}
}

func (m *Monitor) getTapoClient(forceReconnect bool) (*tapo.LocalClient, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if forceReconnect {
		m.tapoClient = nil
	}
	if m.tapoClient != nil {
		return m.tapoClient, nil
	}

	client := tapo.NewLocalClient(m.httpClient)
	if err := client.Connect(m.cfg.TapoDeviceIP, m.cfg.TapoEmail, m.cfg.TapoPassword, forceReconnect); err != nil {
		return nil, err
	}
	m.tapoClient = client
	return client, nil
}

func (m *Monitor) readEnergyUsage(client *tapo.LocalClient) DeviceStatus {
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	eu, err := client.GetEnergyUsage()
	if err != nil {
		return DeviceStatus{
			Success:      false,
			DeviceOnline: false,
			Power:        0,
			Error:        err.Error(),
			Timestamp:    ts,
		}
	}
	status := DeviceStatus{
		Success:      true,
		DeviceOnline: true,
		Power:        eu.CurrentPowerW,
		TotalEnergy:  eu.TodayEnergyWh,
		Timestamp:    ts,
	}
	if eu.VoltageV != 0 {
		status.Voltage = eu.VoltageV
	}
	if eu.CurrentA != 0 {
		status.Current = eu.CurrentA
	}
	return status
}

// GetDeviceStatus reads current power from the plug, reconnecting on session errors.
func (m *Monitor) GetDeviceStatus() DeviceStatus {
	client, err := m.getTapoClient(false)
	if err != nil {
		log.Printf("❌ Error getting device status: %v", err)
		return DeviceStatus{
			Success:      false,
			DeviceOnline: false,
			Power:        0,
			Error:        err.Error(),
			Timestamp:    time.Now().UTC().Format(time.RFC3339Nano),
		}
	}

	status := m.readEnergyUsage(client)
	if status.Success {
		return status
	}
	if !tapo.IsSessionError(fmt.Errorf("%s", status.Error)) {
		log.Printf("❌ Error getting device status: %s", status.Error)
		return status
	}

	log.Printf("🔄 Tapo session expired, reconnecting...")
	client, err = m.getTapoClient(true)
	if err != nil {
		log.Printf("❌ Error getting device status: %v", err)
		return DeviceStatus{
			Success:      false,
			DeviceOnline: false,
			Power:        0,
			Error:        err.Error(),
			Timestamp:    time.Now().UTC().Format(time.RFC3339Nano),
		}
	}
	status = m.readEnergyUsage(client)
	if !status.Success {
		log.Printf("❌ Error getting device status: %s", status.Error)
	}
	return status
}

// CheckDryerStatus runs one detection cycle (parity with checkDryerStatus).
func (m *Monitor) CheckDryerStatus() CheckResult {
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	deviceStatus := m.GetDeviceStatus()
	if !deviceStatus.Success {
		log.Printf("⚠️  Device offline: %s", deviceStatus.Error)
		return CheckResult{
			Success:   false,
			Error:     deviceStatus.Error,
			Timestamp: ts,
		}
	}

	currentPower := deviceStatus.Power
	t := m.thresholds()
	log.Printf(
		"⚡ Power: %.1fW (heating: >%dW, finished: <%dW, off: <%dW, previous: %.1fW)",
		currentPower, t.HeatingThreshold, t.CoolingThreshold, t.OffThreshold, m.state.Snapshot().PreviousPower,
	)

	ev := m.state.ApplyReading(currentPower, t)
	for _, line := range ev.LogLines {
		log.Print(line)
	}

	var notificationResult *notify.Result
	if ev.ShouldNotify {
		result := m.notifier.Send(notify.Payload{
			CurrentPower:  currentPower,
			PreviousPower: ev.PreviousPower,
		})
		notificationResult = &result
		if result.Success {
			m.state.MarkNotificationSent()
			ev.NotificationSent = true
		}
	}

	return CheckResult{
		Success:                 true,
		CurrentPower:            currentPower,
		WasRunning:              ev.WasRunning,
		IsRunning:               ev.IsRunning,
		IsHeating:               ev.IsHeating,
		IsOff:                   ev.IsOff,
		IsCooling:               ev.IsCooling,
		IsFinishedReading:       ev.IsFinishedReading,
		HasSeenHeatingThisCycle: ev.HasSeenHeatingThisCycle,
		ConsecutiveLowReadings:  ev.ConsecutiveLowReadings,
		NotificationSent:        m.state.Snapshot().NotificationSent,
		NotificationResult:      notificationResult,
		Timestamp:               ts,
	}
}

// ValidateCredentials connects once at startup (parity with validateCredentials).
func (m *Monitor) ValidateCredentials() bool {
	log.Printf("🔐 Validating Tapo credentials...")
	client, err := m.getTapoClient(false)
	if err != nil {
		log.Printf("❌ Credential validation failed!")
		log.Printf("   Error: %v", err)
		log.Print("")
		log.Print(tapo.AuthTroubleshooting())
		log.Print("")
		log.Print("Server will continue running, but monitoring will fail until credentials are fixed.")
		log.Print("")
		return false
	}

	eu, err := client.GetEnergyUsage()
	if err != nil {
		log.Printf("❌ Credential validation failed!")
		log.Printf("   Error: %v", err)
		log.Print("")
		log.Print(tapo.AuthTroubleshooting())
		log.Print("")
		log.Print("Server will continue running, but monitoring will fail until credentials are fixed.")
		log.Print("")
		return false
	}

	log.Printf("✅ Credentials validated successfully!")
	log.Printf("📊 Device is online and responding")
	log.Printf("⚡ Current power: %.1fW", eu.CurrentPowerW)

	if m.cfg.NtfyEnabled() {
		log.Printf("📱 Push notifications enabled: %s/%s", strings.TrimRight(m.cfg.NtfyServer, "/"), m.cfg.NtfyTopic)
	} else {
		log.Printf("📱 Push notifications disabled (set NTFY_TOPIC to enable)")
	}
	if m.cfg.EmailEnabled() {
		log.Printf("📧 Email notifications enabled: %s", m.cfg.EmailTo)
	} else {
		log.Printf("📧 Email notifications disabled (missing EMAIL_TO or POSTMARK_API_TOKEN)")
	}
	log.Print("")
	return true
}
