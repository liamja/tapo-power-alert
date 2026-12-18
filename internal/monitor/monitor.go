package monitor

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/liamja/tapo-power-alert/internal/config"
	"github.com/liamja/tapo-power-alert/internal/dryer"
	"github.com/liamja/tapo-power-alert/internal/notify"
	"github.com/liamja/tapo-power-alert/internal/opsecret"
	"github.com/liamja/tapo-power-alert/internal/tapo"
)

// Auth alert behaviour:
//   - On the first credential/auth failure of an outage, send one ntfy alert
//     (unless 1Password self-heal succeeds first).
//   - While the outage continues, do not re-alert more than once per 24h.
//   - When authentication succeeds again, reset so the next outage alerts once.
const authRealertInterval = 24 * time.Hour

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
	opResolver opsecret.Resolver

	mu         sync.Mutex
	tapoClient *tapo.LocalClient

	// Auth-failure alert dedup (guarded by mu).
	authAlertSent   bool
	authLastAlertAt time.Time

	// 1Password refresh cooldown (guarded by mu).
	opLastRefreshAttempt time.Time

	// now is injectable for tests.
	now func() time.Time
}

// Option configures an optional Monitor dependency (tests).
type Option func(*Monitor)

// WithSecretResolver overrides the 1Password secret resolver.
func WithSecretResolver(r opsecret.Resolver) Option {
	return func(m *Monitor) { m.opResolver = r }
}

// WithClock overrides the time source (tests).
func WithClock(now func() time.Time) Option {
	return func(m *Monitor) { m.now = now }
}

// New creates a Monitor.
func New(cfg *config.Config, httpClient *http.Client, opts ...Option) *Monitor {
	m := &Monitor{
		cfg:        cfg,
		httpClient: httpClient,
		state:      dryer.NewState(),
		notifier:   notify.NewSender(cfg, httpClient),
		now:        time.Now,
	}
	if cfg != nil && cfg.OnePasswordEnabled() {
		m.opResolver = opsecret.NewCLIResolver(cfg.OpServiceAccountToken, cfg.OpCLIPath)
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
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
	if forceReconnect {
		m.tapoClient = nil
	}
	if m.tapoClient != nil {
		c := m.tapoClient
		m.mu.Unlock()
		return c, nil
	}
	email := m.cfg.TapoEmail
	password := m.cfg.TapoPassword
	ip := m.cfg.TapoDeviceIP
	m.mu.Unlock()

	client := tapo.NewLocalClient(m.httpClient)
	err := client.Connect(ip, email, password, forceReconnect)
	if err == nil {
		m.mu.Lock()
		m.tapoClient = client
		m.noteAuthSuccessLocked()
		m.mu.Unlock()
		return client, nil
	}

	if tapo.IsCredentialMismatch(err) && m.cfg.OnePasswordEnabled() {
		if healed, healedClient := m.tryOnePasswordRefresh(forceReconnect); healed {
			return healedClient, nil
		}
	}

	if tapo.IsAuthFailure(err) {
		m.maybeSendAuthFailureAlert()
	}
	return nil, err
}

// tryOnePasswordRefresh fetches a fresh password from 1Password (with cooldown),
// updates in-memory credentials, retries KLAP auth, and on success persists
// TAPO_PASSWORD to the .env file. Returns true when auth recovers.
func (m *Monitor) tryOnePasswordRefresh(quiet bool) (bool, *tapo.LocalClient) {
	m.mu.Lock()
	cooldown := m.cfg.OpRefreshCooldown
	if cooldown <= 0 {
		cooldown = 15 * time.Minute
	}
	now := m.now()
	if !m.opLastRefreshAttempt.IsZero() && now.Sub(m.opLastRefreshAttempt) < cooldown {
		m.mu.Unlock()
		log.Printf("🔐 1Password refresh skipped (cooldown; next attempt after %s)", cooldown)
		return false, nil
	}
	m.opLastRefreshAttempt = now
	ref := m.cfg.OpTapoPasswordRef
	current := m.cfg.TapoPassword
	resolver := m.opResolver
	envFile := m.cfg.EnvFile
	email := m.cfg.TapoEmail
	ip := m.cfg.TapoDeviceIP
	m.mu.Unlock()

	if resolver == nil {
		log.Printf("🔐 1Password refresh configured but resolver unavailable")
		return false, nil
	}

	log.Printf("🔐 KLAP auth failed; fetching latest Tapo password from 1Password…")
	ctx, cancel := context.WithTimeout(context.Background(), opsecret.DefaultResolveTimeout)
	defer cancel()

	fresh, err := resolver.Resolve(ctx, ref)
	if err != nil {
		log.Printf("🔐 1Password password fetch failed (details omitted)")
		return false, nil
	}
	if fresh == current {
		log.Printf("🔐 1Password password unchanged; not retrying KLAP with the same credentials")
		return false, nil
	}

	client := tapo.NewLocalClient(m.httpClient)
	if err := client.Connect(ip, email, fresh, quiet); err != nil {
		log.Printf("🔐 Fetched 1Password password still failed KLAP auth")
		return false, nil
	}

	m.mu.Lock()
	m.cfg.TapoPassword = fresh
	m.tapoClient = client
	m.noteAuthSuccessLocked()
	m.mu.Unlock()

	if envFile != "" {
		if err := config.UpdateEnvFileKey(envFile, "TAPO_PASSWORD", fresh); err != nil {
			log.Printf("🔐 Password refreshed in memory but failed to persist to .env: %v", err)
		} else {
			log.Printf("🔐 Password refreshed from 1Password and persisted to .env")
		}
	} else {
		log.Printf("🔐 Password refreshed from 1Password (in memory; no .env path to persist)")
	}
	return true, client
}

func (m *Monitor) noteAuthSuccessLocked() {
	m.authAlertSent = false
	m.authLastAlertAt = time.Time{}
}

func (m *Monitor) maybeSendAuthFailureAlert() {
	m.mu.Lock()
	now := m.now()
	shouldAlert := !m.authAlertSent || (!m.authLastAlertAt.IsZero() && now.Sub(m.authLastAlertAt) >= authRealertInterval)
	if !shouldAlert {
		m.mu.Unlock()
		return
	}
	m.authAlertSent = true
	m.authLastAlertAt = now
	m.mu.Unlock()

	if !m.cfg.NtfyEnabled() {
		log.Printf("⚠️  Tapo authentication failed (ntfy not configured; no auth alert sent)")
		return
	}
	log.Printf("⚠️  Tapo authentication failed — sending auth-failure ntfy alert")
	result := m.notifier.SendAuthFailureAlert()
	if !result.Success {
		log.Printf("⚠️  Auth-failure ntfy alert failed to send")
	}
}

// AuthAlertState is exported for tests.
type AuthAlertState struct {
	AlertSent   bool
	LastAlertAt time.Time
}

// AuthAlertSnapshot returns the current auth-alert dedup state (tests).
func (m *Monitor) AuthAlertSnapshot() AuthAlertState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return AuthAlertState{AlertSent: m.authAlertSent, LastAlertAt: m.authLastAlertAt}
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
	if m.cfg.OnePasswordEnabled() {
		cli := m.cfg.OpCLIPath
		if cli == "" {
			cli = "op"
		}
		log.Printf("🔐 1Password password refresh enabled (op CLI: %s; ref configured; token present)", cli)
	}
	log.Print("")
	return true
}
