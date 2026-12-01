package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/liamja/tapo-power-alert/internal/config"
	"github.com/liamja/tapo-power-alert/internal/httpserver"
	"github.com/liamja/tapo-power-alert/internal/monitor"
	"github.com/liamja/tapo-power-alert/internal/netutil"
)

func main() {
	log.SetFlags(0)

	envFile := flag.String("env-file", "", "Path to .env file (default: ENV_FILE or ./.env)")
	dnsServer := flag.String("dns-server", "", "DNS server host:port for fallback resolver (default: DNS_SERVER or 1.1.1.1:53)")
	flag.Parse()

	log.Print("🚀 Starting Tapo Power Alert...")
	log.Print("")

	cfg, err := config.Load(*envFile)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}
	if *dnsServer != "" {
		cfg.DNSServer = *dnsServer
	}

	if missing := cfg.ValidateRequired(); len(missing) > 0 {
		log.Print("❌ Missing required environment variables:")
		for _, name := range missing {
			log.Printf("   • %s", name)
		}
		log.Print("")
		log.Print("Please create a .env file with these variables. See .env.example for details.")
		log.Print("")
		os.Exit(1)
	}

	if cfg.PostmarkAPIToken == "" {
		log.Print("⚠️  POSTMARK_API_TOKEN not set - email notifications will be disabled")
	}
	if cfg.EmailTo == "" {
		log.Print("⚠️  EMAIL_TO not set - email notifications will be disabled")
	}
	if cfg.NtfyTopic == "" {
		log.Print("⚠️  NTFY_TOPIC not set - push notifications will be disabled")
	}
	if !cfg.NtfyEnabled() && !cfg.EmailEnabled() {
		log.Print("⚠️  No notification channels configured - set NTFY_TOPIC and/or email settings")
	}
	log.Print("")

	httpClient := netutil.NewHTTPClient(netutil.Options{
		DNSServer: cfg.DNSServer,
		Timeout:   30 * time.Second,
	})

	mon := monitor.New(cfg, httpClient)
	credentialsValid := mon.ValidateCredentials()

	status := "⚠️  Running in degraded mode"
	if credentialsValid {
		status = "✅ Ready to monitor"
	}

	if cfg.Port != nil {
		log.Printf("🚀 Tapo Power Alert running on http://localhost:%d", *cfg.Port)
	} else {
		log.Print("🚀 Tapo Power Alert running (HTTP API disabled)")
	}
	log.Printf("   Status: %s", status)
	log.Printf("📊 Heating threshold: %dW", cfg.HeatingThreshold)
	log.Printf("📊 Cooling threshold: %dW (below = finishing)", cfg.CoolingThreshold)
	log.Printf("📊 Off threshold: %dW", cfg.OffThreshold)
	log.Printf("🔁 Cooldown readings: %d (every %ds)", cfg.CooldownReadings, cfg.CheckIntervalSecs)
	log.Printf("🔁 Rearm readings: %d (consecutive at or above %dW after a notification)", cfg.RearmReadings, cfg.CoolingThreshold)
	log.Printf("🌐 %s", netutil.DescribeResolver(cfg.DNSServer))

	// Start monitoring loop
	go func() {
		runCheck := func() {
			log.Printf("\n⏰ %s - Checking dryer status...", time.Now().UTC().Format(time.RFC3339Nano))
			mon.CheckDryerStatus()
		}
		runCheck()
		ticker := time.NewTicker(time.Duration(cfg.CheckIntervalSecs) * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			runCheck()
		}
	}()

	if cfg.Port != nil {
		srv := httpserver.New(cfg, mon)
		addr := fmt.Sprintf(":%d", *cfg.Port)
		httpServer := &http.Server{
			Addr:              addr,
			Handler:           srv.Handler(),
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("HTTP server error: %v", err)
			}
		}()
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Print("Shutting down...")
}
