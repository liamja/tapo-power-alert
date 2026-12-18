// Package opsecret resolves optional 1Password Service Account secret references
// by shelling out to the 1Password CLI (`op`). No WASM/wazero dependency — keeps
// the binary safe on older ARM64 Android kernels that SIGILL on wazero CPU probes.
package opsecret

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Resolver fetches a secret value for an op:// reference.
type Resolver interface {
	Resolve(ctx context.Context, secretRef string) (string, error)
}

// CLIResolver resolves secrets by running `op read --no-newline <ref>`.
// OP_SERVICE_ACCOUNT_TOKEN is passed only via the child process environment
// (never on the command line, never logged).
type CLIResolver struct {
	token   string
	cliPath string
	// runner is injectable for tests. When nil, uses exec.CommandContext.
	runner func(ctx context.Context, cliPath string, args []string, env []string) (stdout, stderr []byte, err error)
}

// NewCLIResolver returns a Resolver that shells out to the 1Password CLI.
// token must be non-empty; cliPath may be empty (defaults to "op", resolved via PATH).
func NewCLIResolver(token, cliPath string) *CLIResolver {
	if cliPath == "" {
		cliPath = "op"
	}
	return &CLIResolver{token: token, cliPath: cliPath}
}

// Resolve returns the secret for secretRef (e.g. op://Vault/Item/password).
// Errors never include the secret value or the service account token.
func (r *CLIResolver) Resolve(ctx context.Context, secretRef string) (string, error) {
	if r == nil || r.token == "" {
		return "", fmt.Errorf("1password: service account token not configured")
	}
	if err := validateRef(secretRef); err != nil {
		return "", err
	}

	cliPath := r.cliPath
	if cliPath == "" {
		cliPath = "op"
	}

	env := childEnvWithToken(r.token)
	args := []string{"read", "--no-newline", secretRef}

	var stdout, stderr []byte
	var err error
	if r.runner != nil {
		stdout, stderr, err = r.runner(ctx, cliPath, args, env)
	} else {
		stdout, stderr, err = runOp(ctx, cliPath, args, env)
	}

	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || isNotFound(err) {
			return "", fmt.Errorf("1password: op CLI not found (%q); install the linux/arm64 op binary and set OP_CLI_PATH if needed", cliPath)
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("1password: op read timed out")
		}
		// Never surface stdout (may contain the secret) or raw stderr (may echo env hints).
		_ = stdout
		_ = stderr
		return "", fmt.Errorf("1password: op read failed: %w", sanitizeErr(err))
	}

	secret := strings.TrimRight(string(stdout), "\r\n")
	if secret == "" {
		return "", fmt.Errorf("1password: resolved secret is empty")
	}
	return secret, nil
}

func runOp(ctx context.Context, cliPath string, args []string, env []string) (stdout, stderr []byte, err error) {
	cmd := exec.CommandContext(ctx, cliPath, args...)
	cmd.Env = env
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.Bytes(), errBuf.Bytes(), err
}

// childEnvWithToken builds the child environment: current env with
// OP_SERVICE_ACCOUNT_TOKEN set/overridden. Token is never placed on argv.
func childEnvWithToken(token string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+1)
	for _, e := range base {
		if strings.HasPrefix(e, "OP_SERVICE_ACCOUNT_TOKEN=") {
			continue
		}
		out = append(out, e)
	}
	out = append(out, "OP_SERVICE_ACCOUNT_TOKEN="+token)
	return out
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) && errors.Is(pathErr.Err, os.ErrNotExist) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "executable file not found") ||
		strings.Contains(msg, "no such file or directory")
}

// FuncResolver adapts a function to Resolver (for tests).
type FuncResolver func(ctx context.Context, secretRef string) (string, error)

// Resolve implements Resolver.
func (f FuncResolver) Resolve(ctx context.Context, secretRef string) (string, error) {
	return f(ctx, secretRef)
}

func validateRef(ref string) error {
	if !strings.HasPrefix(ref, "op://") {
		return fmt.Errorf("1password: secret reference must start with op://")
	}
	rest := strings.TrimPrefix(ref, "op://")
	parts := strings.Split(rest, "/")
	if len(parts) < 3 {
		return fmt.Errorf("1password: expected op://vault/item/field")
	}
	for _, p := range parts {
		if strings.TrimSpace(p) == "" {
			return fmt.Errorf("1password: empty path segment in secret reference")
		}
	}
	return nil
}

// sanitizeErr redacts obvious token-shaped substrings from error text.
func sanitizeErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.Contains(msg, "ops_") {
		return fmt.Errorf("1password request failed (details redacted)")
	}
	return err
}

// DefaultResolveTimeout is used when a caller does not set a context deadline.
const DefaultResolveTimeout = 30 * time.Second
