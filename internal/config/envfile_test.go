package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateEnvFileKeyPreservesCommentsAndOthers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	original := "" +
		"# Tapo Configuration\n" +
		"TAPO_EMAIL=dryer@example.com\n" +
		"TAPO_PASSWORD=old-secret\n" +
		"TAPO_DEVICE_IP=192.168.1.50\n" +
		"\n" +
		"# Push\n" +
		"NTFY_TOPIC=topic-xyz\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := UpdateEnvFileKey(path, "TAPO_PASSWORD", "new-secret"); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("perm=%o want 0600", info.Mode().Perm())
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, "# Tapo Configuration\n") {
		t.Fatal("comment lost")
	}
	if !strings.Contains(text, "TAPO_EMAIL=dryer@example.com\n") {
		t.Fatal("other key lost")
	}
	if !strings.Contains(text, "TAPO_PASSWORD=new-secret\n") {
		t.Fatalf("password not updated:\n%s", text)
	}
	if strings.Contains(text, "old-secret") {
		t.Fatal("old password still present")
	}
	if !strings.Contains(text, "NTFY_TOPIC=topic-xyz\n") {
		t.Fatal("ntfy topic lost")
	}
}

func TestUpdateEnvFileKeyQuotesSpecialChars(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("TAPO_PASSWORD=plain\nFOO=bar\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	special := `p@ss #word "quoted" and more`
	if err := UpdateEnvFileKey(path, "TAPO_PASSWORD", special); err != nil {
		t.Fatal(err)
	}

	// Clear env so Load reads from file.
	for _, k := range []string{"TAPO_PASSWORD", "FOO", "TAPO_EMAIL", "TAPO_DEVICE_IP"} {
		_ = os.Unsetenv(k)
	}
	// Load needs required fields — write them too.
	_ = UpdateEnvFileKey(path, "TAPO_EMAIL", "a@b.c")
	_ = UpdateEnvFileKey(path, "TAPO_DEVICE_IP", "1.2.3.4")

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TapoPassword != special {
		t.Fatalf("round-trip password=%q want %q", cfg.TapoPassword, special)
	}
}

func TestUpdateEnvFileKeyAppendsWhenMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("FOO=bar\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpdateEnvFileKey(path, "TAPO_PASSWORD", "added"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "TAPO_PASSWORD=added\n") {
		t.Fatalf("not appended:\n%s", got)
	}
}

func TestQuoteEnvValue(t *testing.T) {
	if q := quoteEnvValue("simple"); q != "simple" {
		t.Fatalf("got %q", q)
	}
	if q := quoteEnvValue("a b"); q != `"a b"` {
		t.Fatalf("got %q", q)
	}
	if q := quoteEnvValue(`say "hi"`); q != `"say \"hi\""` {
		t.Fatalf("got %q", q)
	}
	if q := quoteEnvValue(""); q != `""` {
		t.Fatalf("got %q", q)
	}
}

func TestOnePasswordEnabled(t *testing.T) {
	cfg := &Config{}
	if cfg.OnePasswordEnabled() {
		t.Fatal("expected disabled")
	}
	cfg.OpServiceAccountToken = "ops_x"
	if cfg.OnePasswordEnabled() {
		t.Fatal("still need ref")
	}
	cfg.OpTapoPasswordRef = "op://v/i/password"
	if !cfg.OnePasswordEnabled() {
		t.Fatal("expected enabled")
	}
}
