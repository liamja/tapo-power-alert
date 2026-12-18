package monitor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liamja/tapo-power-alert/internal/config"
	"github.com/liamja/tapo-power-alert/internal/opsecret"
	"github.com/liamja/tapo-power-alert/internal/tapo"
)

type fakeTapo struct {
	mu sync.Mutex
	// passwordOK is the password that will produce a successful handshake1.
	passwordOK string
	email      string
	failEnergy bool
}

func (f *fakeTapo) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/app/handshake1", func(w http.ResponseWriter, r *http.Request) {
		localSeed, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		pw := f.passwordOK
		email := f.email
		f.mu.Unlock()
		w.Header().Set("Set-Cookie", "TP_SESSIONID=testsession")
		if pw == "" {
			_, _ = w.Write(tapo.Handshake1MismatchBody())
			return
		}
		_, _ = w.Write(tapo.Handshake1OKBody(localSeed, email, pw))
	})
	mux.HandleFunc("/app/handshake2", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/app/request", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		fail := f.failEnergy
		f.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// Encrypted payload — LocalClient expects decryptable body.
		// For ValidateCredentials / GetEnergyUsage we need a real cipher session.
		// After handshake the client has a cipher; we cannot easily forge encrypted
		// responses without the session keys. Tests that need energy use a
		// connect-only path, or skip energy validation.
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("not-valid-ciphertext"))
	})
	return mux
}

func (f *fakeTapo) setPassword(pw string) {
	f.mu.Lock()
	f.passwordOK = pw
	f.mu.Unlock()
}

func testCfg(t *testing.T, envPath, deviceURL, topic string) *config.Config {
	t.Helper()
	// deviceURL is like http://127.0.0.1:port — we need host:port for TapoDeviceIP
	host := strings.TrimPrefix(deviceURL, "http://")
	cfg := &config.Config{
		TapoEmail:         "user@example.com",
		TapoPassword:      "wrong-password",
		TapoDeviceIP:      host,
		NtfyTopic:         topic,
		NtfyServer:        "", // set by caller to httptest URL
		EnvFile:           envPath,
		RunningThreshold:  800,
		HeatingThreshold:  1500,
		OffThreshold:      50,
		CoolingThreshold:  100,
		CooldownReadings:  3,
		RearmReadings:     3,
		CheckIntervalSecs: 60,
		OpRefreshCooldown: 15 * time.Minute,
	}
	return cfg
}

func TestAuthFailureAlertDedupAndRecovery(t *testing.T) {
	var ntfyCount atomic.Int32
	var lastTitle atomic.Value

	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		if title, ok := payload["title"].(string); ok {
			lastTitle.Store(title)
			if strings.Contains(title, "Auth Failed") {
				ntfyCount.Add(1)
			}
		}
		// Ensure no secrets leaked into notification body.
		raw := string(body)
		if strings.Contains(raw, "wrong-password") || strings.Contains(raw, "ops_") {
			t.Errorf("secret leaked into ntfy payload: %s", raw)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ntfy.Close()

	plug := &fakeTapo{email: "user@example.com", passwordOK: ""} // always mismatch
	tapoSrv := httptest.NewServer(plug.handler())
	defer tapoSrv.Close()

	clock := time.Date(2026, 3, 18, 12, 0, 0, 0, time.UTC)
	cfg := testCfg(t, "", tapoSrv.URL, "test-topic")
	cfg.NtfyServer = ntfy.URL
	cfg.TapoPassword = "wrong-password"

	mon := New(cfg, tapoSrv.Client(), WithClock(func() time.Time { return clock }))

	// First failure → one alert
	_, err := mon.getTapoClient(false)
	if err == nil || !tapo.IsCredentialMismatch(err) {
		t.Fatalf("expected credential mismatch, got %v", err)
	}
	if ntfyCount.Load() != 1 {
		t.Fatalf("ntfy count=%d want 1", ntfyCount.Load())
	}
	snap := mon.AuthAlertSnapshot()
	if !snap.AlertSent {
		t.Fatal("expected alert sent flag")
	}

	// Second failure within 24h → no new alert
	clock = clock.Add(time.Hour)
	_, _ = mon.getTapoClient(true)
	if ntfyCount.Load() != 1 {
		t.Fatalf("ntfy count=%d want still 1", ntfyCount.Load())
	}

	// After 24h still failing → re-alert once
	clock = clock.Add(authRealertInterval)
	_, _ = mon.getTapoClient(true)
	if ntfyCount.Load() != 2 {
		t.Fatalf("ntfy count=%d want 2 after 24h", ntfyCount.Load())
	}

	// Recovery: plug accepts current password → resets alert state
	plug.setPassword("wrong-password")
	_, err = mon.getTapoClient(true)
	if err != nil {
		t.Fatalf("expected auth success after password match: %v", err)
	}
	snap = mon.AuthAlertSnapshot()
	if snap.AlertSent {
		t.Fatal("alert state should reset after success")
	}

	// New outage → alerts again
	plug.setPassword("")
	mon.mu.Lock()
	mon.tapoClient = nil
	mon.mu.Unlock()
	_, _ = mon.getTapoClient(true)
	if ntfyCount.Load() != 3 {
		t.Fatalf("ntfy count=%d want 3 after new outage", ntfyCount.Load())
	}
}

func TestOnePasswordRefreshHappyPathSkipsAlert(t *testing.T) {
	var ntfyCount atomic.Int32
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		if title, ok := payload["title"].(string); ok && strings.Contains(title, "Auth Failed") {
			ntfyCount.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ntfy.Close()

	plug := &fakeTapo{email: "user@example.com", passwordOK: "fresh-password"}
	tapoSrv := httptest.NewServer(plug.handler())
	defer tapoSrv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte(
		"TAPO_EMAIL=user@example.com\nTAPO_PASSWORD=stale-password\nTAPO_DEVICE_IP=x\n# keep me\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := testCfg(t, envPath, tapoSrv.URL, "topic")
	cfg.NtfyServer = ntfy.URL
	cfg.TapoPassword = "stale-password"
	cfg.OpServiceAccountToken = "ops_test_token"
	cfg.OpTapoPasswordRef = "op://Home/Tapo/password"
	cfg.OpRefreshCooldown = time.Minute

	var resolveCalls atomic.Int32
	resolver := opsecret.FuncResolver(func(ctx context.Context, ref string) (string, error) {
		resolveCalls.Add(1)
		if ref != "op://Home/Tapo/password" {
			t.Fatalf("ref=%s", ref)
		}
		return "fresh-password", nil
	})

	mon := New(cfg, tapoSrv.Client(), WithSecretResolver(resolver))
	client, err := mon.getTapoClient(false)
	if err != nil {
		t.Fatalf("expected self-heal success: %v", err)
	}
	if client == nil {
		t.Fatal("nil client")
	}
	if ntfyCount.Load() != 0 {
		t.Fatalf("auth alert should be skipped after self-heal, got %d", ntfyCount.Load())
	}
	if resolveCalls.Load() != 1 {
		t.Fatalf("resolve calls=%d", resolveCalls.Load())
	}
	if cfg.TapoPassword != "fresh-password" {
		t.Fatalf("in-memory password not updated")
	}
	raw, _ := os.ReadFile(envPath)
	text := string(raw)
	if !strings.Contains(text, "TAPO_PASSWORD=fresh-password\n") {
		t.Fatalf(".env not updated:\n%s", text)
	}
	if !strings.Contains(text, "# keep me\n") {
		t.Fatal("comment not preserved")
	}
}

func TestOnePasswordRefreshBackoffAndUnchangedFallback(t *testing.T) {
	var ntfyCount atomic.Int32
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		if title, ok := payload["title"].(string); ok && strings.Contains(title, "Auth Failed") {
			ntfyCount.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ntfy.Close()

	plug := &fakeTapo{email: "user@example.com", passwordOK: ""} // never accepts
	tapoSrv := httptest.NewServer(plug.handler())
	defer tapoSrv.Close()

	clock := time.Date(2026, 3, 18, 12, 0, 0, 0, time.UTC)
	cfg := testCfg(t, "", tapoSrv.URL, "topic")
	cfg.NtfyServer = ntfy.URL
	cfg.TapoPassword = "same"
	cfg.OpServiceAccountToken = "ops_x"
	cfg.OpTapoPasswordRef = "op://v/i/password"
	cfg.OpRefreshCooldown = 10 * time.Minute

	var resolveCalls atomic.Int32
	resolver := opsecret.FuncResolver(func(ctx context.Context, ref string) (string, error) {
		resolveCalls.Add(1)
		return "same", nil // unchanged
	})

	mon := New(cfg, tapoSrv.Client(),
		WithSecretResolver(resolver),
		WithClock(func() time.Time { return clock }),
	)

	_, err := mon.getTapoClient(false)
	if err == nil {
		t.Fatal("expected auth failure")
	}
	if resolveCalls.Load() != 1 {
		t.Fatalf("resolve=%d", resolveCalls.Load())
	}
	if ntfyCount.Load() != 1 {
		t.Fatalf("expected ntfy fallback alert, got %d", ntfyCount.Load())
	}

	// Within cooldown: no new resolve, no new alert
	clock = clock.Add(time.Minute)
	_, _ = mon.getTapoClient(true)
	if resolveCalls.Load() != 1 {
		t.Fatalf("cooldown broken: resolve=%d", resolveCalls.Load())
	}
	if ntfyCount.Load() != 1 {
		t.Fatalf("dedup broken: ntfy=%d", ntfyCount.Load())
	}

	// After cooldown: resolve again, still unchanged → still no extra alert (dedup)
	clock = clock.Add(10 * time.Minute)
	_, _ = mon.getTapoClient(true)
	if resolveCalls.Load() != 2 {
		t.Fatalf("expected second resolve after cooldown, got %d", resolveCalls.Load())
	}
	if ntfyCount.Load() != 1 {
		t.Fatalf("should stay deduped, ntfy=%d", ntfyCount.Load())
	}
}

func TestOnePasswordFetchFailureFallsBackToAlert(t *testing.T) {
	var ntfyCount atomic.Int32
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ntfyCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer ntfy.Close()

	plug := &fakeTapo{email: "user@example.com", passwordOK: ""}
	tapoSrv := httptest.NewServer(plug.handler())
	defer tapoSrv.Close()

	cfg := testCfg(t, "", tapoSrv.URL, "topic")
	cfg.NtfyServer = ntfy.URL
	cfg.OpServiceAccountToken = "ops_x"
	cfg.OpTapoPasswordRef = "op://v/i/password"

	resolver := opsecret.FuncResolver(func(ctx context.Context, ref string) (string, error) {
		return "", context.DeadlineExceeded
	})

	mon := New(cfg, tapoSrv.Client(), WithSecretResolver(resolver))
	_, err := mon.getTapoClient(false)
	if err == nil {
		t.Fatal("expected failure")
	}
	if ntfyCount.Load() != 1 {
		t.Fatalf("expected alert after 1Password failure, got %d", ntfyCount.Load())
	}
}

func TestTransientNetworkDoesNotAlert(t *testing.T) {
	var ntfyCount atomic.Int32
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ntfyCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer ntfy.Close()

	// Server that closes immediately → connection error (transient)
	tapoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("no hijack")
		}
		conn, _, _ := hj.Hijack()
		_ = conn.Close()
	}))
	defer tapoSrv.Close()

	cfg := testCfg(t, "", tapoSrv.URL, "topic")
	cfg.NtfyServer = ntfy.URL

	mon := New(cfg, tapoSrv.Client())
	_, err := mon.getTapoClient(false)
	if err == nil {
		t.Fatal("expected network error")
	}
	if tapo.IsAuthFailure(err) {
		t.Fatalf("should not classify as auth failure: %v", err)
	}
	if ntfyCount.Load() != 0 {
		t.Fatalf("transient errors must not send auth alert, got %d", ntfyCount.Load())
	}
}
