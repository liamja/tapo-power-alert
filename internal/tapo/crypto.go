package tapo

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

func sha1Sum(data []byte) []byte {
	sum := sha1.Sum(data)
	return sum[:]
}

func sha256Sum(parts ...[]byte) []byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

func md5Sum(parts ...[]byte) []byte {
	h := md5.New()
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

func concat(parts ...[]byte) []byte {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	out := make([]byte, 0, n)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// Auth hash variants matching server.js / KLAP.

func generateAuthHashV2(username, password string) []byte {
	return sha256Sum(sha1Sum([]byte(username)), sha1Sum([]byte(password)))
}

func generateAuthHashV1(username, password string) []byte {
	return md5Sum(md5Sum([]byte(username)), md5Sum([]byte(password)))
}

func handshake1HashV2(localSeed, remoteSeed, authHash []byte) []byte {
	return sha256Sum(localSeed, remoteSeed, authHash)
}

func handshake1HashV1(localSeed, remoteSeed, authHash []byte) []byte {
	// Intentionally omits remoteSeed — matches server.js handshake1HashV1.
	return sha256Sum(localSeed, authHash)
}

func handshake2HashV2(localSeed, remoteSeed, authHash []byte) []byte {
	return sha256Sum(remoteSeed, localSeed, authHash)
}

func handshake2HashV1(localSeed, remoteSeed, authHash []byte) []byte {
	// Intentionally omits localSeed — matches server.js handshake2HashV1.
	return sha256Sum(remoteSeed, authHash)
}

type handshake1Fn func(localSeed, remoteSeed, authHash []byte) []byte
type handshake2Fn func(localSeed, remoteSeed, authHash []byte) []byte

type authCandidate struct {
	label      string
	authHash   []byte
	handshake1 handshake1Fn
	handshake2 handshake2Fn
}

func buildAuthCandidates(username, password string) []authCandidate {
	return []authCandidate{
		{
			label:      "KLAP v2 (Tapo account)",
			authHash:   generateAuthHashV2(username, password),
			handshake1: handshake1HashV2,
			handshake2: handshake2HashV2,
		},
		{
			label:      "KLAP v1 (Tapo account)",
			authHash:   generateAuthHashV1(username, password),
			handshake1: handshake1HashV1,
			handshake2: handshake2HashV1,
		},
		{
			label:      "KLAP v2 (blank credentials)",
			authHash:   generateAuthHashV2("", ""),
			handshake1: handshake1HashV2,
			handshake2: handshake2HashV2,
		},
		{
			label:      "KLAP v1 (blank credentials)",
			authHash:   generateAuthHashV1("", ""),
			handshake1: handshake1HashV1,
			handshake2: handshake2HashV1,
		},
		{
			label:      "KLAP v2 (Tapo factory default)",
			authHash:   generateAuthHashV2("test@tp-link.net", "test"),
			handshake1: handshake1HashV2,
			handshake2: handshake2HashV2,
		},
	}
}

// KlapCipher encrypts/decrypts KLAP request payloads (AES-128-CBC + SHA-256 sig).
type KlapCipher struct {
	key       []byte
	iv        []byte
	sig       []byte
	seq       int32
	seqCounter int32
}

// NewKlapCipher derives session keys from handshake seeds and auth hash.
func NewKlapCipher(localSeed, remoteSeed, userHash []byte) (*KlapCipher, error) {
	localHash := concat(localSeed, remoteSeed, userHash)
	key := keyDerive(localHash)
	iv, seq := ivDerive(localHash)
	sig := sigDerive(localHash)
	return &KlapCipher{key: key, iv: iv, sig: sig, seq: seq}, nil
}

func keyDerive(localHash []byte) []byte {
	return sha256Sum([]byte("lsk"), localHash)[:16]
}

func ivDerive(localHash []byte) (iv []byte, seq int32) {
	hash := sha256Sum([]byte("iv"), localHash)
	iv = hash[:12]
	seq = int32(binary.BigEndian.Uint32(hash[len(hash)-4:]))
	return iv, seq
}

func sigDerive(localHash []byte) []byte {
	return sha256Sum([]byte("ldk"), localHash)[:28]
}

func (c *KlapCipher) getIvSeq(seq int32) []byte {
	seqBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(seqBuf, uint32(seq))
	return concat(c.iv, seqBuf)
}

// Encrypt encrypts UTF-8 JSON and returns signed payload + sequence number.
func (c *KlapCipher) Encrypt(data []byte) (payload []byte, seq int32, err error) {
	c.seqCounter++
	currentSeq := c.seq + c.seqCounter

	block, err := aes.NewCipher(c.key)
	if err != nil {
		return nil, 0, err
	}
	padded := pkcs7Pad(data, aes.BlockSize)
	encrypted := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, c.getIvSeq(currentSeq)).CryptBlocks(encrypted, padded)

	seqBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(seqBuf, uint32(currentSeq))
	signature := sha256Sum(c.sig, seqBuf, encrypted)

	return concat(signature, encrypted), currentSeq, nil
}

// Decrypt verifies length and decrypts a KLAP response for the given seq.
func (c *KlapCipher) Decrypt(seq int32, encryptedData []byte) ([]byte, error) {
	if len(encryptedData) < 32 {
		return nil, fmt.Errorf("encrypted data too short")
	}
	cipherBytes := encryptedData[32:]

	block, err := aes.NewCipher(c.key)
	if err != nil {
		return nil, err
	}
	if len(cipherBytes)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("ciphertext length not multiple of block size")
	}
	decrypted := make([]byte, len(cipherBytes))
	cipher.NewCBCDecrypter(block, c.getIvSeq(seq)).CryptBlocks(decrypted, cipherBytes)
	return pkcs7Unpad(decrypted, aes.BlockSize)
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+pad)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(pad)
	}
	return out
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, fmt.Errorf("invalid PKCS7 padding length")
	}
	pad := int(data[len(data)-1])
	if pad == 0 || pad > blockSize || pad > len(data) {
		return nil, fmt.Errorf("invalid PKCS7 padding")
	}
	for i := len(data) - pad; i < len(data); i++ {
		if data[i] != byte(pad) {
			return nil, fmt.Errorf("invalid PKCS7 padding bytes")
		}
	}
	return data[:len(data)-pad], nil
}
