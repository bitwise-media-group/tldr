// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
)

// sealer encrypts and authenticates cookie payloads with AES-256-GCM. The key
// is derived from the OIDC client secret with HKDF, so tldr needs no secret
// of its own: every replica derives the same key from the same DexClient
// Secret, and rotating the client secret signs everyone out.
type sealer struct {
	aead cipher.AEAD
}

const hkdfInfo = "tldr cookie sealing v1"

func newSealer(clientSecret string) (*sealer, error) {
	if clientSecret == "" {
		return nil, errors.New("empty client secret")
	}
	key, err := hkdf.Key(sha256.New, []byte(clientSecret), nil, hkdfInfo, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead: aead}, nil
}

// seal encodes v as JSON and seals it, binding it to name (the cookie name)
// as additional data so one cookie can never be replayed as another.
func (s *sealer) seal(name string, v any) (string, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := s.aead.Seal(nonce, nonce, plain, []byte(name))
	return base64.RawURLEncoding.EncodeToString(out), nil
}

var errTampered = errors.New("cookie failed authentication")

// open reverses seal; any tampering, truncation or a cookie sealed under a
// different name or key fails with errTampered. The decoding is strict, so a
// sealed value opens under exactly one spelling: base64's last character
// otherwise has unused bits that could be flipped without changing the bytes
// (found by FuzzSessionCookie).
func (s *sealer) open(name, value string, v any) error {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || len(raw) < s.aead.NonceSize() {
		return errTampered
	}
	nonce, ct := raw[:s.aead.NonceSize()], raw[s.aead.NonceSize():]
	plain, err := s.aead.Open(nil, nonce, ct, []byte(name))
	if err != nil {
		return errTampered
	}
	return json.Unmarshal(plain, v)
}
