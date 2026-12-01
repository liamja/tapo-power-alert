package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config holds all runtime settings. Env var names match the Bun server's .env.
type Config struct {
	TapoEmail    string
	TapoPassword string
	TapoDeviceIP string

	EmailFrom        string
	EmailTo          string
	PostmarkAPIToken string

	NtfyTopic  string
	NtfyServer string

	APIKey string

	RunningThreshold  int
	HeatingThreshold  int
	OffThreshold      int
	CoolingThreshold  int
	CooldownReadings  int
	RearmReadings     int
	CheckIntervalSecs int

	// Port is nil when the HTTP API is disabled (PORT empty or "0").
	Port *int

	// DNSServer is an optional DNS host:port used when the system resolver fails
	// (common on Android/Termux which has no /etc/resolv.conf).
	DNSServer string

	EnvFile string
}

// Load reads optional .env then environment variables.
// envFile may be empty; then ENV_FILE env or ".env" in the working directory is tried.
func Load(envFile string) (*Config, error) {
	path := envFile
	if path == "" {
		path = os.Getenv("ENV_FILE")
	}
	if path == "" {
		path = ".env"
	}

	if err := loadDotEnv(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load env file %s: %w", path, err)
	}

	cfg := &Config{
		TapoEmail:         os.Getenv("TAPO_EMAIL"),
		TapoPassword:      os.Getenv("TAPO_PASSWORD"),
		TapoDeviceIP:      os.Getenv("TAPO_DEVICE_IP"),
		EmailFrom:         os.Getenv("EMAIL_FROM"),
		EmailTo:           os.Getenv("EMAIL_TO"),
		PostmarkAPIToken:  os.Getenv("POSTMARK_API_TOKEN"),
		NtfyTopic:         os.Getenv("NTFY_TOPIC"),
		NtfyServer:        getenvDefault("NTFY_SERVER", "https://ntfy.sh"),
		APIKey:            os.Getenv("API_KEY"),
		RunningThreshold:  getenvIntDefault("RUNNING_THRESHOLD", 800),
		HeatingThreshold:  getenvIntDefault("HEATING_THRESHOLD", 1500),
		OffThreshold:      getenvIntDefault("OFF_THRESHOLD", 50),
		CoolingThreshold:  getenvIntDefault("COOLING_THRESHOLD", 100),
		CooldownReadings:  getenvIntDefault("COOLDOWN_READINGS", 3),
		RearmReadings:     getenvIntDefault("REARM_READINGS", 3),
		CheckIntervalSecs: getenvIntDefault("CHECK_INTERVAL", 60),
		Port:              parsePort(os.Getenv("PORT")),
		DNSServer:         getenvDefault("DNS_SERVER", "1.1.1.1:53"),
		EnvFile:           path,
	}

	return cfg, nil
}

// ValidateRequired checks Tapo credentials. Returns missing var names.
func (c *Config) ValidateRequired() []string {
	var missing []string
	if c.TapoEmail == "" {
		missing = append(missing, "TAPO_EMAIL")
	}
	if c.TapoPassword == "" {
		missing = append(missing, "TAPO_PASSWORD")
	}
	if c.TapoDeviceIP == "" {
		missing = append(missing, "TAPO_DEVICE_IP")
	}
	return missing
}

// EmailEnabled reports whether Postmark email notifications are configured.
func (c *Config) EmailEnabled() bool {
	return c.PostmarkAPIToken != "" && c.EmailTo != ""
}

// NtfyEnabled reports whether ntfy push notifications are configured.
func (c *Config) NtfyEnabled() bool {
	return c.NtfyTopic != ""
}

// parsePort mirrors server.js: undefined → 3000; empty/"0"/invalid → disabled (nil).
func parsePort(value string) *int {
	if value == "" {
		// Bun: process.env.PORT undefined → 3000. After .env load, missing key is "".
		// Match .env.example default and JS when PORT is unset in the process env
		// before any file: treat truly unset as 3000. Once loadDotEnv runs, an
		// absent PORT key leaves the env unset; if set to empty in .env we disable.
		if _, ok := os.LookupEnv("PORT"); !ok {
			p := 3000
			return &p
		}
		return nil
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed == "0" {
		return nil
	}
	port, err := strconv.Atoi(trimmed)
	if err != nil || port <= 0 {
		return nil
	}
	return &port
}

func getenvDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getenvIntDefault(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

// loadDotEnv loads KEY=VALUE pairs into the process environment without
// overwriting variables that are already set (so real env wins over .env).
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Allow inline comments after unquoted values: KEY=val # comment
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			} else if i := strings.Index(val, " #"); i >= 0 {
				val = strings.TrimSpace(val[:i])
			}
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, val); err != nil {
			return fmt.Errorf("line %d: %w", lineNum, err)
		}
	}
	return scanner.Err()
}
