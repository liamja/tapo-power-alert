package opsecret

import (
	"strings"
	"testing"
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

type errWith string

func (e errWith) Error() string { return string(e) }
