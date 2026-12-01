package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/liamja/tapo-power-alert/internal/config"
	"github.com/liamja/tapo-power-alert/internal/monitor"
)

func TestRootAndHealthNoAuth(t *testing.T) {
	cfg := &config.Config{APIKey: "secret"}
	s := New(cfg, monitor.New(cfg, http.DefaultClient))
	h := s.Handler()

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	if rr.Code != 200 || rr.Body.String() != "Tapo Power Alert is running" {
		t.Fatalf("GET / → %d %q", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rr.Code != 200 {
		t.Fatalf("health status %d", rr.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "healthy" {
		t.Fatalf("body=%v", body)
	}
}

func TestAPIKeyRequired(t *testing.T) {
	cfg := &config.Config{APIKey: "secret"}
	s := New(cfg, monitor.New(cfg, http.DefaultClient))
	h := s.Handler()

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/state", nil))
	if rr.Code != 401 {
		t.Fatalf("want 401, got %d", rr.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/state", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("bearer auth failed: %d %s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/state?key=secret", nil))
	if rr.Code != 200 {
		t.Fatalf("query key auth failed: %d", rr.Code)
	}
}

func TestReset(t *testing.T) {
	cfg := &config.Config{}
	mon := monitor.New(cfg, http.DefaultClient)
	s := New(cfg, mon)
	h := s.Handler()

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/reset", nil))
	if rr.Code != 200 {
		t.Fatalf("reset %d", rr.Code)
	}
	var body map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &body)
	if body["success"] != true {
		t.Fatalf("body=%v", body)
	}
}
