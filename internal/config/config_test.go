package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFromDotEnv(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	content := "" +
		"TAPO_EMAIL=dryer@example.com\n" +
		"TAPO_PASSWORD=s3cret\n" +
		"TAPO_DEVICE_IP=192.168.1.50\n" +
		"NTFY_TOPIC=topic-xyz\n" +
		"HEATING_THRESHOLD=1600\n" +
		"PORT=0\n" +
		"# comment\n" +
		"DNS_SERVER=8.8.8.8\n"
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	// Clear relevant env so .env wins
	keys := []string{
		"TAPO_EMAIL", "TAPO_PASSWORD", "TAPO_DEVICE_IP", "NTFY_TOPIC",
		"HEATING_THRESHOLD", "PORT", "DNS_SERVER", "NTFY_SERVER",
		"RUNNING_THRESHOLD", "OFF_THRESHOLD", "COOLING_THRESHOLD",
		"COOLDOWN_READINGS", "REARM_READINGS", "CHECK_INTERVAL", "ENV_FILE",
	}
	for _, k := range keys {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}

	cfg, err := Load(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TapoEmail != "dryer@example.com" || cfg.TapoPassword != "s3cret" || cfg.TapoDeviceIP != "192.168.1.50" {
		t.Fatalf("tapo fields wrong: %+v", cfg)
	}
	if cfg.NtfyTopic != "topic-xyz" {
		t.Fatalf("topic=%s", cfg.NtfyTopic)
	}
	if cfg.HeatingThreshold != 1600 {
		t.Fatalf("heating=%d", cfg.HeatingThreshold)
	}
	if cfg.Port != nil {
		t.Fatalf("PORT=0 should disable HTTP, got %v", *cfg.Port)
	}
	if cfg.DNSServer != "8.8.8.8" {
		t.Fatalf("dns=%s", cfg.DNSServer)
	}
	if cfg.NtfyServer != "https://ntfy.sh" {
		t.Fatalf("ntfy server default=%s", cfg.NtfyServer)
	}
	if cfg.RearmReadings != 3 {
		t.Fatalf("rearm default=%d", cfg.RearmReadings)
	}
	if missing := cfg.ValidateRequired(); len(missing) != 0 {
		t.Fatalf("unexpected missing: %v", missing)
	}
}

func TestEnvOverridesDotEnv(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "custom.env")
	if err := os.WriteFile(envPath, []byte("TAPO_EMAIL=from-file\nTAPO_PASSWORD=pw\nTAPO_DEVICE_IP=1.2.3.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAPO_EMAIL", "from-env")
	t.Setenv("TAPO_PASSWORD", "pw")
	t.Setenv("TAPO_DEVICE_IP", "1.2.3.4")

	cfg, err := Load(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TapoEmail != "from-env" {
		t.Fatalf("expected env to win, got %s", cfg.TapoEmail)
	}
}

func TestParsePortDefaults(t *testing.T) {
	_ = os.Unsetenv("PORT")
	if p := parsePort(""); p == nil || *p != 3000 {
		t.Fatalf("unset PORT should default to 3000, got %v", p)
	}
	t.Setenv("PORT", "")
	if p := parsePort(""); p != nil {
		t.Fatalf("empty PORT should disable, got %v", *p)
	}
	t.Setenv("PORT", "0")
	if p := parsePort("0"); p != nil {
		t.Fatalf("PORT=0 should disable")
	}
	t.Setenv("PORT", "8080")
	if p := parsePort("8080"); p == nil || *p != 8080 {
		t.Fatalf("PORT=8080 got %v", p)
	}
}

func TestValidateRequired(t *testing.T) {
	cfg := &Config{}
	missing := cfg.ValidateRequired()
	if len(missing) != 3 {
		t.Fatalf("missing=%v", missing)
	}
}

func TestInlineCommentsInDotEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("TAPO_EMAIL=a@b.c\nTAPO_PASSWORD=pw\nTAPO_DEVICE_IP=10.0.0.1\nRUNNING_THRESHOLD=900 # watts\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"TAPO_EMAIL", "TAPO_PASSWORD", "TAPO_DEVICE_IP", "RUNNING_THRESHOLD"} {
		_ = os.Unsetenv(k)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RunningThreshold != 900 {
		t.Fatalf("running=%d", cfg.RunningThreshold)
	}
}

func TestRearmReadingsFromDotEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := "" +
		"TAPO_EMAIL=a@b.c\n" +
		"TAPO_PASSWORD=pw\n" +
		"TAPO_DEVICE_IP=10.0.0.1\n" +
		"REARM_READINGS=2 # consecutive above cooling\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"TAPO_EMAIL", "TAPO_PASSWORD", "TAPO_DEVICE_IP", "REARM_READINGS"} {
		_ = os.Unsetenv(k)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RearmReadings != 2 {
		t.Fatalf("rearm=%d", cfg.RearmReadings)
	}
}
