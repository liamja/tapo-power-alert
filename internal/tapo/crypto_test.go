package tapo

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestGenerateAuthHashKnownVectors(t *testing.T) {
	// Independent Python hashlib vectors matching server.js TapoCrypto helpers.
	wantV2, _ := hex.DecodeString("b039216532fc844e9ae0cc8fe3ea911c9ba09c641bb96a3e1f776d93f7b5ae9b")
	wantV1, _ := hex.DecodeString("9d6ce791ce44316e9e52fc1bc9d36496")
	if got := generateAuthHashV2("user@example.com", "secret"); !bytes.Equal(got, wantV2) {
		t.Fatalf("authHashV2=%x want %x", got, wantV2)
	}
	if got := generateAuthHashV1("user@example.com", "secret"); !bytes.Equal(got, wantV1) {
		t.Fatalf("authHashV1=%x want %x", got, wantV1)
	}
}

func TestKlapDeriveKnownVector(t *testing.T) {
	local := []byte("0123456789abcdef")
	remote := []byte("fedcba9876543210")
	auth := generateAuthHashV2("a", "b")
	c, err := NewKlapCipher(local, remote, auth)
	if err != nil {
		t.Fatal(err)
	}
	wantKey, _ := hex.DecodeString("7babc7e40c0f03243c3246021b1c5619")
	wantIV, _ := hex.DecodeString("5eea6ed2bcc5295ea297d5ff")
	wantSig, _ := hex.DecodeString("0f1be004391750822aac3408fb50ad39096f3f7ab297d755708974a1")
	if !bytes.Equal(c.key, wantKey) {
		t.Fatalf("key=%x", c.key)
	}
	if !bytes.Equal(c.iv, wantIV) {
		t.Fatalf("iv=%x", c.iv)
	}
	if !bytes.Equal(c.sig, wantSig) {
		t.Fatalf("sig=%x", c.sig)
	}
	if c.seq != 25229469 {
		t.Fatalf("seq=%d", c.seq)
	}
}

func TestAuthHashV1AndV2Differ(t *testing.T) {
	v1 := generateAuthHashV1("a@b.c", "pw")
	v2 := generateAuthHashV2("a@b.c", "pw")
	if bytes.Equal(v1, v2) {
		t.Fatal("v1 and v2 auth hashes should differ")
	}
	if len(v1) != 16 {
		t.Fatalf("v1 md5 length=%d", len(v1))
	}
	if len(v2) != 32 {
		t.Fatalf("v2 sha256 length=%d", len(v2))
	}
}

func TestHandshakeHashOrdering(t *testing.T) {
	local := bytes.Repeat([]byte{0x01}, 16)
	remote := bytes.Repeat([]byte{0x02}, 16)
	auth := bytes.Repeat([]byte{0x03}, 32)

	h1v2 := handshake1HashV2(local, remote, auth)
	h2v2 := handshake2HashV2(local, remote, auth)
	if bytes.Equal(h1v2, h2v2) {
		t.Fatal("handshake1 and handshake2 v2 hashes should differ (seed order)")
	}

	// v1 handshake1 ignores remoteSeed
	h1v1a := handshake1HashV1(local, remote, auth)
	h1v1b := handshake1HashV1(local, bytes.Repeat([]byte{0xff}, 16), auth)
	if !bytes.Equal(h1v1a, h1v1b) {
		t.Fatal("handshake1 v1 should ignore remoteSeed")
	}

	// v1 handshake2 ignores localSeed
	h2v1a := handshake2HashV1(local, remote, auth)
	h2v1b := handshake2HashV1(bytes.Repeat([]byte{0xff}, 16), remote, auth)
	if !bytes.Equal(h2v1a, h2v1b) {
		t.Fatal("handshake2 v1 should ignore localSeed")
	}
}

func TestKlapCipherRoundTrip(t *testing.T) {
	local := bytes.Repeat([]byte{0x10}, 16)
	remote := bytes.Repeat([]byte{0x20}, 16)
	auth := generateAuthHashV2("tapo@example.com", "password")

	c, err := NewKlapCipher(local, remote, auth)
	if err != nil {
		t.Fatal(err)
	}

	plain := []byte(`{"method":"get_energy_usage","requestTimeMilis":1,"terminalUUID":"00-00-00-00-00-00"}`)
	payload, seq, err := c.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) < 32 {
		t.Fatalf("payload too short: %d", len(payload))
	}
	if seq == 0 && c.seq == 0 {
		// seq is base+counter; counter starts at 1 so seq == base+1
	}

	got, err := c.Decrypt(seq, payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("round-trip mismatch:\n got=%s\nwant=%s", got, plain)
	}
}

func TestKlapKeyDeriveDeterministic(t *testing.T) {
	local := []byte("0123456789abcdef")
	remote := []byte("fedcba9876543210")
	auth := generateAuthHashV2("a", "b")

	c1, err := NewKlapCipher(local, remote, auth)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := NewKlapCipher(local, remote, auth)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c1.key, c2.key) || !bytes.Equal(c1.iv, c2.iv) || !bytes.Equal(c1.sig, c2.sig) || c1.seq != c2.seq {
		t.Fatal("cipher derivation not deterministic")
	}
	if len(c1.key) != 16 || len(c1.iv) != 12 || len(c1.sig) != 28 {
		t.Fatalf("unexpected key sizes key=%d iv=%d sig=%d", len(c1.key), len(c1.iv), len(c1.sig))
	}
}

func TestPKCS7PadUnpad(t *testing.T) {
	for _, n := range []int{0, 1, 15, 16, 17, 32} {
		in := bytes.Repeat([]byte{'x'}, n)
		padded := pkcs7Pad(in, 16)
		if len(padded)%16 != 0 {
			t.Fatalf("n=%d padded len not aligned", n)
		}
		out, err := pkcs7Unpad(padded, 16)
		if err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		if !bytes.Equal(out, in) {
			t.Fatalf("n=%d round-trip failed", n)
		}
	}
}

func TestBuildAuthCandidatesIncludesFactoryDefault(t *testing.T) {
	cands := buildAuthCandidates("user@x.com", "pw")
	if len(cands) != 5 {
		t.Fatalf("candidates=%d want 5", len(cands))
	}
	found := false
	for _, c := range cands {
		if c.label == "KLAP v2 (Tapo factory default)" {
			found = true
			want := generateAuthHashV2("test@tp-link.net", "test")
			if !bytes.Equal(c.authHash, want) {
				t.Fatal("factory default hash mismatch")
			}
		}
	}
	if !found {
		t.Fatal("missing factory default candidate")
	}
}

func TestEncryptIncrementsSeq(t *testing.T) {
	local := bytes.Repeat([]byte{0xaa}, 16)
	remote := bytes.Repeat([]byte{0xbb}, 16)
	auth := generateAuthHashV1("u", "p")
	c, err := NewKlapCipher(local, remote, auth)
	if err != nil {
		t.Fatal(err)
	}
	_, seq1, err := c.Encrypt([]byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	_, seq2, err := c.Encrypt([]byte("two"))
	if err != nil {
		t.Fatal(err)
	}
	if seq2 != seq1+1 {
		t.Fatalf("seq2=%d seq1=%d", seq2, seq1)
	}
}
