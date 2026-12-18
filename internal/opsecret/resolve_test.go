package opsecret

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestValidateRef(t *testing.T) {
	cases := []struct {
		ref string
		ok  bool
	}{
		{"op://Vault/Item/password", true},
		{"op://Vault/Item/section/password", true},
		{"op://v/i/f", true},
		{"vault/item/password", false},
		{"op://Vault/Item", false},
		{"op://Vault//password", false},
		{"", false},
	}
	for _, tc := range cases {
		err := validateRef(tc.ref)
		if tc.ok && err != nil {
			t.Fatalf("ref %q: unexpected err %v", tc.ref, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("ref %q: expected error", tc.ref)
		}
	}
}

func TestSanitizeErrRedactsToken(t *testing.T) {
	err := sanitizeErr(errWith("auth failed ops_abcdefghijklmnopqrstuvwxyz"))
	if err == nil {
		t.Fatal("nil")
	}
	if strings.Contains(err.Error(), "ops_") {
		t.Fatalf("token leaked: %v", err)
	}
}

func TestCLIResolverHappyPath(t *testing.T) {
	r := NewCLIResolver("ops_test_token", "/fake/op")
	var sawArgs []string
	var sawEnv []string
	r.runner = func(ctx context.Context, cliPath string, args []string, env []string) ([]byte, []byte, error) {
		if cliPath != "/fake/op" {
			t.Fatalf("cliPath=%s", cliPath)
		}
		sawArgs = append([]string{}, args...)
		sawEnv = append([]string{}, env...)
		return []byte("fresh-secret\n"), nil, nil
	}

	got, err := r.Resolve(context.Background(), "op://Vault/Item/password")
	if err != nil {
		t.Fatal(err)
	}
	if got != "fresh-secret" {
		t.Fatalf("got %q", got)
	}
	if len(sawArgs) != 3 || sawArgs[0] != "read" || sawArgs[1] != "--no-newline" || sawArgs[2] != "op://Vault/Item/password" {
		t.Fatalf("args=%v", sawArgs)
	}
	for _, a := range sawArgs {
		if strings.Contains(a, "ops_") {
			t.Fatalf("token on argv: %v", sawArgs)
		}
	}
	found := false
	for _, e := range sawEnv {
		if e == "OP_SERVICE_ACCOUNT_TOKEN=ops_test_token" {
			found = true
		}
		if strings.HasPrefix(e, "OP_SERVICE_ACCOUNT_TOKEN=") && e != "OP_SERVICE_ACCOUNT_TOKEN=ops_test_token" {
			t.Fatalf("unexpected token env: %s", e)
		}
	}
	if !found {
		t.Fatal("OP_SERVICE_ACCOUNT_TOKEN missing from child env")
	}
}

func TestCLIResolverTrimsCRLF(t *testing.T) {
	r := NewCLIResolver("ops_x", "op")
	r.runner = func(ctx context.Context, cliPath string, args []string, env []string) ([]byte, []byte, error) {
		return []byte("pw\r\n"), nil, nil
	}
	got, err := r.Resolve(context.Background(), "op://v/i/password")
	if err != nil {
		t.Fatal(err)
	}
	if got != "pw" {
		t.Fatalf("got %q", got)
	}
}

func TestCLIResolverMissingBinary(t *testing.T) {
	r := NewCLIResolver("ops_x", "op-missing-binary")
	r.runner = func(ctx context.Context, cliPath string, args []string, env []string) ([]byte, []byte, error) {
		return nil, nil, exec.ErrNotFound
	}
	_, err := r.Resolve(context.Background(), "op://v/i/password")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "op CLI not found") {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(err.Error(), "ops_") {
		t.Fatalf("token leaked: %v", err)
	}
}

func TestCLIResolverTimeout(t *testing.T) {
	r := NewCLIResolver("ops_x", "op")
	r.runner = func(ctx context.Context, cliPath string, args []string, env []string) ([]byte, []byte, error) {
		return nil, nil, context.DeadlineExceeded
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	_, err := r.Resolve(ctx, "op://v/i/password")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err=%v", err)
	}
}

func TestCLIResolverEmptySecret(t *testing.T) {
	r := NewCLIResolver("ops_x", "op")
	r.runner = func(ctx context.Context, cliPath string, args []string, env []string) ([]byte, []byte, error) {
		return []byte("\n"), nil, nil
	}
	_, err := r.Resolve(context.Background(), "op://v/i/password")
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("err=%v", err)
	}
}

func TestCLIResolverInvalidRef(t *testing.T) {
	r := NewCLIResolver("ops_x", "op")
	r.runner = func(ctx context.Context, cliPath string, args []string, env []string) ([]byte, []byte, error) {
		t.Fatal("runner should not be called")
		return nil, nil, nil
	}
	_, err := r.Resolve(context.Background(), "not-a-ref")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestCLIResolverFailureDoesNotLeakStdout(t *testing.T) {
	r := NewCLIResolver("ops_secret_token", "op")
	r.runner = func(ctx context.Context, cliPath string, args []string, env []string) ([]byte, []byte, error) {
		return []byte("super-secret-password"), []byte("ops_secret_token leaked?"), errors.New("exit status 1")
	}
	_, err := r.Resolve(context.Background(), "op://v/i/password")
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if strings.Contains(msg, "super-secret-password") || strings.Contains(msg, "ops_") {
		t.Fatalf("secret/token leaked in error: %v", err)
	}
}

func TestCLIResolverDefaultsPath(t *testing.T) {
	r := NewCLIResolver("ops_x", "")
	if r.cliPath != "op" {
		t.Fatalf("cliPath=%q", r.cliPath)
	}
}

func TestChildEnvWithTokenOverrides(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "ops_old")
	t.Setenv("OTHER", "keep")
	env := childEnvWithToken("ops_new")
	var tokenCount int
	for _, e := range env {
		if strings.HasPrefix(e, "OP_SERVICE_ACCOUNT_TOKEN=") {
			tokenCount++
			if e != "OP_SERVICE_ACCOUNT_TOKEN=ops_new" {
				t.Fatalf("got %s", e)
			}
		}
	}
	if tokenCount != 1 {
		t.Fatalf("tokenCount=%d", tokenCount)
	}
}

type errWith string

func (e errWith) Error() string { return string(e) }
