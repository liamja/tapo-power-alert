package notify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/liamja/tapo-power-alert/internal/config"
)

// Payload is the dryer-finished notification content.
type Payload struct {
	CurrentPower  float64
	PreviousPower float64
}

// ChannelResult is the outcome of one notification channel.
type ChannelResult struct {
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	MessageID string `json:"messageId,omitempty"`
}

// Result aggregates ntfy and/or email outcomes.
type Result struct {
	Success  bool                     `json:"success"`
	Error    string                   `json:"error,omitempty"`
	Channels map[string]ChannelResult `json:"channels"`
}

// Sender sends ntfy and Postmark notifications using cfg and httpClient.
type Sender struct {
	cfg        *config.Config
	httpClient *http.Client
}

// NewSender creates a notification sender.
func NewSender(cfg *config.Config, httpClient *http.Client) *Sender {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Sender{cfg: cfg, httpClient: httpClient}
}

// SendAuthFailureAlert notifies via ntfy that Tapo authentication failed and
// the password likely needs updating. Never includes secrets. No-op when ntfy
// is not configured.
func (s *Sender) SendAuthFailureAlert() Result {
	channels := map[string]ChannelResult{}
	if !s.cfg.NtfyEnabled() {
		return Result{
			Success:  false,
			Error:    "ntfy not configured",
			Channels: channels,
		}
	}
	channels["ntfy"] = s.sendNtfyAuthFailure()
	return Result{Success: channels["ntfy"].Success, Channels: channels}
}

// Send dispatches to all configured channels (parity with server.js sendNotifications).
func (s *Sender) Send(data Payload) Result {
	channels := map[string]ChannelResult{}

	if s.cfg.NtfyEnabled() {
		channels["ntfy"] = s.sendNtfy(data)
	}
	if s.cfg.EmailEnabled() {
		channels["email"] = s.sendEmail(data)
	}

	if len(channels) == 0 {
		log.Printf("⚠️  No notification channels configured, skipping notification")
		return Result{
			Success:  false,
			Error:    "No notification channels configured",
			Channels: channels,
		}
	}

	success := false
	for _, r := range channels {
		if r.Success {
			success = true
			break
		}
	}
	return Result{Success: success, Channels: channels}
}

func (s *Sender) sendNtfy(data Payload) ChannelResult {
	message := fmt.Sprintf(
		"Dryer finished! Power is now %.1fW (was %.1fW).",
		data.CurrentPower, data.PreviousPower,
	)
	return s.postNtfy("🧺 Dryer Finished!", message, 4, []string{"laundry", "white_check_mark"})
}

func (s *Sender) sendNtfyAuthFailure() ChannelResult {
	message := "Tapo authentication failed. Update TAPO_PASSWORD (or refresh it in 1Password) — the dryer monitor cannot authenticate to the plug."
	return s.postNtfy("⚠️ Tapo Auth Failed", message, 5, []string{"warning", "key"})
}

func (s *Sender) postNtfy(title, message string, priority int, tags []string) ChannelResult {
	if !s.cfg.NtfyEnabled() {
		return ChannelResult{Success: false, Error: "ntfy not configured"}
	}

	baseURL := strings.TrimRight(s.cfg.NtfyServer, "/")
	body, err := json.Marshal(map[string]any{
		"topic":    s.cfg.NtfyTopic,
		"title":    title,
		"message":  message,
		"priority": priority,
		"tags":     tags,
	})
	if err != nil {
		return ChannelResult{Success: false, Error: err.Error()}
	}

	req, err := http.NewRequest(http.MethodPost, baseURL, bytes.NewReader(body))
	if err != nil {
		return ChannelResult{Success: false, Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		log.Printf("❌ ntfy notification failed: %v", err)
		return ChannelResult{Success: false, Error: err.Error()}
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errMsg := fmt.Sprintf("ntfy error: %d - %s", resp.StatusCode, string(respBody))
		log.Printf("❌ ntfy notification failed: %s", errMsg)
		return ChannelResult{Success: false, Error: errMsg}
	}

	log.Printf("📱 Push notification sent via ntfy")
	return ChannelResult{Success: true}
}

func (s *Sender) sendEmail(data Payload) ChannelResult {
	if !s.cfg.EmailEnabled() {
		return ChannelResult{Success: false, Error: "Email not configured"}
	}

	from := s.cfg.EmailFrom
	if from == "" {
		from = "Tapo Alert <noreply@yourdomain.com>"
	}

	subject := "🧺 Dryer Finished!"
	textBody := fmt.Sprintf(
		"Your laundry dryer has finished running!\n\nCurrent Power: %.1fW\nPrevious Power: %.1fW\nChecked at: %s\n\n--\nTapo Power Alert",
		data.CurrentPower,
		data.PreviousPower,
		time.Now().Format("1/2/2006, 3:04:05 PM"),
	)

	payload, err := json.Marshal(map[string]any{
		"From":          from,
		"To":            s.cfg.EmailTo,
		"Subject":       subject,
		"TextBody":      textBody,
		"MessageStream": "outbound",
	})
	if err != nil {
		return ChannelResult{Success: false, Error: err.Error()}
	}

	req, err := http.NewRequest(http.MethodPost, "https://api.postmarkapp.com/email", bytes.NewReader(payload))
	if err != nil {
		return ChannelResult{Success: false, Error: err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Postmark-Server-Token", s.cfg.PostmarkAPIToken)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		log.Printf("❌ Email notification failed: %v", err)
		return ChannelResult{Success: false, Error: err.Error()}
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errMsg := fmt.Sprintf("Postmark error: %d - %s", resp.StatusCode, string(respBody))
		log.Printf("❌ Email notification failed: %s", errMsg)
		return ChannelResult{Success: false, Error: errMsg}
	}

	var result struct {
		MessageID string `json:"MessageID"`
	}
	_ = json.Unmarshal(respBody, &result)

	log.Printf("📧 Email notification sent successfully")
	return ChannelResult{Success: true, MessageID: result.MessageID}
}
