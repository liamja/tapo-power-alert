package tapo

import "bytes"

// Handshake1OKBody builds a valid handshake1 response for the v2 auth candidate
// of username/password. Used by tests to stand up a fake P110.
func Handshake1OKBody(localSeed []byte, username, password string) []byte {
	remoteSeed := bytes.Repeat([]byte{0x42}, 16)
	auth := generateAuthHashV2(username, password)
	h := handshake1HashV2(localSeed, remoteSeed, auth)
	out := make([]byte, 0, 48)
	out = append(out, remoteSeed...)
	out = append(out, h...)
	return out
}

// Handshake1MismatchBody returns a 48-byte handshake1 body that will not match
// any local credential candidate (auth failure).
func Handshake1MismatchBody() []byte {
	return bytes.Repeat([]byte{0x99}, 48)
}
