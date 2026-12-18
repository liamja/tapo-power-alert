package tapo

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
)

// KlapProtocol implements the Tapo KLAP local HTTP protocol used by P110.
type KlapProtocol struct {
	httpClient   *http.Client
	cookie       string
	cipher       *KlapCipher
	baseURL      string
	handshake2Fn handshake2Fn
}

// NewKlapProtocol creates a protocol client. httpClient may be nil (uses default).
func NewKlapProtocol(httpClient *http.Client) *KlapProtocol {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &KlapProtocol{
		httpClient:   httpClient,
		handshake2Fn: handshake2HashV2,
	}
}

// Login performs handshake1 + handshake2 and installs the session cipher.
func (p *KlapProtocol) Login(deviceIP, username, password string, quiet bool) error {
	p.baseURL = fmt.Sprintf("http://%s/app", deviceIP)
	p.cookie = ""
	p.cipher = nil

	if !quiet {
		log.Printf("🔌 Connecting to P110 at %s", p.baseURL)
	}

	localSeed, err := randomBytes(16)
	if err != nil {
		return err
	}

	remoteSeed, authHash, hs2, label, err := p.handshake1(localSeed, username, password, quiet)
	if err != nil {
		return err
	}
	p.handshake2Fn = hs2

	if err := p.handshake2(localSeed, remoteSeed, authHash, quiet); err != nil {
		return err
	}

	cipher, err := NewKlapCipher(localSeed, remoteSeed, authHash)
	if err != nil {
		return err
	}
	p.cipher = cipher

	if !quiet {
		log.Printf("✅ KLAP authentication successful (%s)", label)
	}
	return nil
}

func (p *KlapProtocol) handshake1(localSeed []byte, username, password string, quiet bool) (
	remoteSeed, authHash []byte, hs2 handshake2Fn, label string, err error,
) {
	if !quiet {
		log.Printf("🤝 Performing handshake1")
	}

	resp, err := p.httpClient.Post(p.baseURL+"/handshake1", "application/octet-stream", bytes.NewReader(localSeed))
	if err != nil {
		return nil, nil, nil, "", fmt.Errorf("handshake1 request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		return nil, nil, nil, "", fmt.Errorf(
			"%w: handshake1 forbidden (403). Enable Third-Party Compatibility in the Tapo app: Me → Third-Party Services",
			ErrAuthFailure,
		)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, nil, "", fmt.Errorf("handshake1 failed: %d", resp.StatusCode)
	}

	if cookie := resp.Header.Get("Set-Cookie"); cookie != "" {
		if session := extractTPSessionID(cookie); session != "" {
			p.cookie = "TP_SESSIONID=" + session
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, nil, "", err
	}
	if len(body) < 48 {
		return nil, nil, nil, "", fmt.Errorf("invalid handshake1 response length")
	}

	remoteSeed = body[:16]
	serverHash := body[16:48]
	for _, candidate := range buildAuthCandidates(username, password) {
		expected := candidate.handshake1(localSeed, remoteSeed, candidate.authHash)
		if bytes.Equal(serverHash, expected) {
			if !quiet {
				log.Printf("✅ Handshake1 successful (%s)", candidate.label)
			}
			return remoteSeed, candidate.authHash, candidate.handshake2, candidate.label, nil
		}
	}

	return nil, nil, nil, "", fmt.Errorf(
		"%w: authentication failed during handshake1; device responded but credentials did not match",
		ErrCredentialMismatch,
	)
}

func (p *KlapProtocol) handshake2(localSeed, remoteSeed, authHash []byte, quiet bool) error {
	if !quiet {
		log.Printf("🤝 Performing handshake2")
	}

	payload := p.handshake2Fn(localSeed, remoteSeed, authHash)
	req, err := http.NewRequest(http.MethodPost, p.baseURL+"/handshake2", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if p.cookie != "" {
		req.Header.Set("Cookie", p.cookie)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("handshake2 request: %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: handshake2 failed: %d", ErrCredentialMismatch, resp.StatusCode)
		}
		return fmt.Errorf("handshake2 failed: %d", resp.StatusCode)
	}
	if !quiet {
		log.Printf("✅ Handshake2 successful")
	}
	return nil
}

// ExecuteRequest encrypts a JSON request, posts it, and returns decrypted JSON bytes.
func (p *KlapProtocol) ExecuteRequest(requestJSON []byte) ([]byte, error) {
	if p.cipher == nil {
		return nil, fmt.Errorf("not authenticated. Call Login() first")
	}

	payload, seq, err := p.cipher.Encrypt(requestJSON)
	if err != nil {
		return nil, err
	}

	url := fmt.Sprintf("%s/request?seq=%d", p.baseURL, seq)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if p.cookie != "" {
		req.Header.Set("Cookie", p.cookie)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("Session timeout. Need to re-authenticate.")
		}
		return nil, fmt.Errorf("request failed: %d", resp.StatusCode)
	}

	return p.cipher.Decrypt(seq, body)
}

func extractTPSessionID(setCookie string) string {
	// Set-Cookie may contain multiple attributes; take TP_SESSIONID=value
	parts := strings.Split(setCookie, ";")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "TP_SESSIONID=") {
			return strings.TrimPrefix(part, "TP_SESSIONID=")
		}
	}
	// Also handle comma-joined cookies by scanning the raw string
	const prefix = "TP_SESSIONID="
	if i := strings.Index(setCookie, prefix); i >= 0 {
		rest := setCookie[i+len(prefix):]
		if end := strings.IndexAny(rest, ";,"); end >= 0 {
			return rest[:end]
		}
		return rest
	}
	return ""
}

// AuthTroubleshooting returns the same guidance as server.js printAuthTroubleshooting.
func AuthTroubleshooting() string {
	return strings.Join([]string{
		"Authentication troubleshooting:",
		"   1. In the Tapo app: Me → Third-Party Services → enable Third-Party Compatibility",
		"      (toggle off and on if already enabled)",
		"   2. TAPO_EMAIL and TAPO_PASSWORD must match your Tapo account exactly (case-sensitive)",
		"   3. If the plug was set up while other Tapo devices were plugged in, factory-reset",
		"      the P110 and add it again with only this device powered on",
		"   4. Confirm the IP in the Tapo app matches TAPO_DEVICE_IP",
	}, "\n")
}
