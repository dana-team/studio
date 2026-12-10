package broker

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"time"
)

const (
	defaultTTL = 12 * time.Hour
	maxTTL     = 24 * time.Hour
)

// ParseKey reads the broker's signing key: a PKCS#8 PEM Ed25519 private key
// (openssl genpkey -algorithm ed25519).
func ParseKey(pemText string) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("STUDIO_APP_AUTH_KEY is not set or is not a PEM key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("STUDIO_APP_AUTH_KEY: %w", err)
	}
	ek, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("STUDIO_APP_AUTH_KEY must be an Ed25519 key, not %T", k)
	}
	return ek, nil
}

func sessionTTL(s string) (time.Duration, error) {
	if s == "" {
		return defaultTTL, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 || d > maxTTL {
		return 0, fmt.Errorf("appAuth.options.sessionTTL %q: a duration up to %s", s, maxTTL)
	}
	return d, nil
}

func keyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return base64.RawURLEncoding.EncodeToString(sum[:])[:16]
}

func b64(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// sign makes a compact JWS (EdDSA).
func sign(header, claims any, key ed25519.PrivateKey) (string, error) {
	h, err := b64(header)
	if err != nil {
		return "", err
	}
	c, err := b64(claims)
	if err != nil {
		return "", err
	}
	in := h + "." + c
	return in + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(in))), nil
}

func newJTI() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func b64raw(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
