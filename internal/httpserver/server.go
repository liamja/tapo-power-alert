package httpserver

import (
	"encoding/json"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/liamja/tapo-power-alert/internal/config"
	"github.com/liamja/tapo-power-alert/internal/monitor"
)

// Server exposes the same HTTP API as the Bun server.js.
type Server struct {
	cfg *config.Config
	mon *monitor.Monitor
}

// New creates an HTTP API server.
func New(cfg *config.Config, mon *monitor.Monitor) *Server {
	return &Server{cfg: cfg, mon: mon}
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleRoot)
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/check", s.handleCheck)
	mux.HandleFunc("/status", s.handleStatus)
	mux.HandleFunc("/state", s.handleState)
	mux.HandleFunc("/reset", s.handleReset)
	return mux
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("Tapo Power Alert is running"))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "healthy",
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	if denied := s.guard(w, r, "/check"); denied {
		return
	}
	writeJSON(w, http.StatusOK, s.mon.CheckDryerStatus())
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if denied := s.guard(w, r, "/status"); denied {
		return
	}
	writeJSON(w, http.StatusOK, s.mon.GetDeviceStatus())
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if denied := s.guard(w, r, "/state"); denied {
		return
	}
	snap := s.mon.State()
	writeJSON(w, http.StatusOK, map[string]any{
		"previousPower":            snap.PreviousPower,
		"consecutiveLowReadings":   snap.ConsecutiveLowReadings,
		"consecutiveRearmReadings": snap.ConsecutiveRearmReadings,
		"notificationSent":         snap.NotificationSent,
		"hasSeenHeatingThisCycle":  snap.HasSeenHeatingThisCycle,
		"isFirstCheck":             snap.IsFirstCheck,
		"timestamp":                time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	if denied := s.guard(w, r, "/reset"); denied {
		return
	}
	s.mon.ResetState()
	writeJSON(w, http.StatusOK, map[string]any{
		"success":   true,
		"message":   "State reset",
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (s *Server) guard(w http.ResponseWriter, r *http.Request, path string) bool {
	if !s.checkAPIAuth(r) {
		s.logAccess(r, path, false)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
		return true
	}
	s.logAccess(r, path, true)
	return false
}

func (s *Server) checkAPIAuth(r *http.Request) bool {
	if s.cfg.APIKey == "" {
		return true
	}
	headerKey := ""
	if auth := r.Header.Get("Authorization"); auth != "" {
		const prefix = "Bearer "
		if len(auth) >= len(prefix) && strings.EqualFold(auth[:len(prefix)], prefix) {
			headerKey = strings.TrimSpace(auth[len(prefix):])
		} else {
			headerKey = strings.TrimSpace(auth)
		}
	}
	queryKey := r.URL.Query().Get("key")
	return headerKey == s.cfg.APIKey || queryKey == s.cfg.APIKey
}

func (s *Server) logAccess(r *http.Request, path string, authorized bool) {
	auth := "unauthorized"
	if authorized {
		auth = "authorized"
	}
	log.Printf("📡 %s %s %s %s from %s",
		time.Now().UTC().Format(time.RFC3339Nano),
		r.Method,
		path,
		auth,
		clientAddress(r),
	)
}

func clientAddress(r *http.Request) string {
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		parts := strings.Split(forwarded, ",")
		return strings.TrimSpace(parts[0])
	}
	if realIP := r.Header.Get("X-Real-Ip"); realIP != "" {
		return realIP
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	_ = enc.Encode(v)
}
