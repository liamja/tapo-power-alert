package netutil

import "testing"

func TestNormalizeDNSServer(t *testing.T) {
	cases := map[string]string{
		"":            "1.1.1.1:53",
		"1.1.1.1":     "1.1.1.1:53",
		"1.1.1.1:53":  "1.1.1.1:53",
		"8.8.8.8:5353": "8.8.8.8:5353",
	}
	for in, want := range cases {
		if got := NormalizeDNSServer(in); got != want {
			t.Fatalf("NormalizeDNSServer(%q)=%q want %q", in, got, want)
		}
	}
}

func TestRootCAsParsesEmbeddedBundle(t *testing.T) {
	pool := rootCAs()
	if pool == nil {
		t.Fatal("nil pool")
	}
	// Spot-check: embedded bundle must contain at least one cert.
	if len(embeddedCACerts) < 1000 {
		t.Fatalf("embedded CA bundle unexpectedly small: %d bytes", len(embeddedCACerts))
	}
}
