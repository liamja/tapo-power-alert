// Package opsecret resolves optional 1Password Service Account secret references.
//
// Uses github.com/1password/onepassword-sdk-go (pure-Go wazero WASM core) so
// CGO_ENABLED=0 linux/arm64 static builds remain fully statically linked.
package opsecret

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/1password/onepassword-sdk-go"
)

const (
	integrationName    = "tapo-power-alert"
	integrationVersion = "1.0.0"
)

// Resolver fetches a secret value for an op:// reference.
type Resolver interface {
	Resolve(ctx context.Context, secretRef string) (string, error)
}

// SDKResolver resolves secrets via the official 1Password Go SDK.
type SDKResolver struct {
	token string
}

// NewSDKResolver returns a Resolver that authenticates with a service account token.
// token must be non-empty; the caller should gate on config.OnePasswordEnabled().
func NewSDKResolver(token string) *SDKResolver {
	return &SDKResolver{token: token}
}

// Resolve returns the secret for secretRef (e.g. op://Vault/Item/password).
// Errors never include the secret value or the service account token.
func (r *SDKResolver) Resolve(ctx context.Context, secretRef string) (string, error) {
	if r == nil || r.token == "" {
		return "", fmt.Errorf("1password: service account token not configured")
	}
	if err := validateRef(secretRef); err != nil {
		return "", err
	}

	client, err := onepassword.NewClient(
		ctx,
		onepassword.WithServiceAccountToken(r.token),
		onepassword.WithIntegrationInfo(integrationName, integrationVersion),
	)
	if err != nil {
		return "", fmt.Errorf("1password: create client: %w", sanitizeErr(err))
	}

	secret, err := client.Secrets().Resolve(ctx, secretRef)
	if err != nil {
		return "", fmt.Errorf("1password: resolve secret: %w", sanitizeErr(err))
	}
	secret = strings.TrimRight(secret, "\r\n")
	if secret == "" {
		return "", fmt.Errorf("1password: resolved secret is empty")
	}
	return secret, nil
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
const DefaultResolveTimeout = 45 * time.Second
