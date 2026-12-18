package tapo

import (
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
)

func TestIsAuthFailureClassification(t *testing.T) {
	cred := fmt.Errorf("%w: credentials did not match", ErrCredentialMismatch)
	forbidden := fmt.Errorf("%w: handshake1 forbidden (403)", ErrAuthFailure)
	network := fmt.Errorf("handshake1 request: %w", io.EOF)
	timeout := fmt.Errorf("handshake1 request: %w", &net.OpError{Op: "dial", Err: errors.New("i/o timeout")})
	session := errors.New("Session timeout. Need to re-authenticate.")
	generic := errors.New("handshake1 failed: 500")

	cases := []struct {
		name       string
		err        error
		auth       bool
		cred       bool
		transient  bool
		sessionErr bool
	}{
		{"credential mismatch", cred, true, true, false, false},
		{"forbidden 403", forbidden, true, false, false, false},
		{"eof", network, false, false, true, false},
		{"timeout", timeout, false, false, true, false},
		{"session", session, false, false, false, true},
		{"generic http", generic, false, false, false, false},
		{"nil", nil, false, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAuthFailure(tc.err); got != tc.auth {
				t.Fatalf("IsAuthFailure=%v want %v", got, tc.auth)
			}
			if got := IsCredentialMismatch(tc.err); got != tc.cred {
				t.Fatalf("IsCredentialMismatch=%v want %v", got, tc.cred)
			}
			if got := IsTransientNetworkError(tc.err); got != tc.transient {
				t.Fatalf("IsTransientNetworkError=%v want %v", got, tc.transient)
			}
			if got := IsSessionError(tc.err); got != tc.sessionErr {
				t.Fatalf("IsSessionError=%v want %v", got, tc.sessionErr)
			}
		})
	}
}

func TestCredentialMismatchIsAuthFailure(t *testing.T) {
	err := fmt.Errorf("%w: boom", ErrCredentialMismatch)
	if !IsAuthFailure(err) {
		t.Fatal("credential mismatch should count as auth failure")
	}
	if IsTransientNetworkError(err) {
		t.Fatal("credential mismatch must not be transient")
	}
}
