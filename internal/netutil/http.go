package netutil

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

//go:embed cacert.pem
var embeddedCACerts []byte

// Options configures an Android/Termux-friendly HTTP client.
type Options struct {
	// DNSServer is host:port for a fallback DNS server (e.g. "1.1.1.1:53").
	// Used when the system resolver fails (no /etc/resolv.conf on Android).
	DNSServer string
	Timeout   time.Duration
}

// NewHTTPClient returns an *http.Client with embedded TLS roots and a DNS
// resolver that dials DNSServer (needed on Android/Termux without resolv.conf).
func NewHTTPClient(opts Options) *http.Client {
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	dnsServer := NormalizeDNSServer(opts.DNSServer)

	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			d := net.Dialer{Timeout: 5 * time.Second}
			// Prefer the configured public resolver so Android without
			// /etc/resolv.conf can still resolve ntfy.sh / Postmark.
			conn, err := d.DialContext(ctx, "udp", dnsServer)
			if err == nil {
				return conn, nil
			}
			// Fall back to whatever address the stack asked for.
			return d.DialContext(ctx, network, address)
		},
	}

	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Resolver:  resolver,
	}

	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig: &tls.Config{
			RootCAs: rootCAs(),
		},
	}

	return &http.Client{
		Timeout:   opts.Timeout,
		Transport: transport,
	}
}

func rootCAs() *x509.CertPool {
	pool := x509.NewCertPool()
	// Embedded Mozilla CA bundle — Android's cert store is not at Linux paths.
	if ok := pool.AppendCertsFromPEM(embeddedCACerts); !ok {
		log.Printf("⚠️  Failed to parse embedded CA bundle")
	}
	return pool
}

// NormalizeDNSServer ensures host:port form (default 1.1.1.1:53).
func NormalizeDNSServer(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "1.1.1.1:53"
	}
	if _, _, err := net.SplitHostPort(s); err == nil {
		return s
	}
	return net.JoinHostPort(s, "53")
}

// DescribeResolver returns a short human-readable DNS config line.
func DescribeResolver(dnsServer string) string {
	return fmt.Sprintf("DNS fallback: %s", NormalizeDNSServer(dnsServer))
}
