package broker

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/ports"
)

var update = flag.Bool("update", false, "rewrite sdk/test/fixtures/broker.json")

func pemKey(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func seedKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte(strings.Repeat(string(rune('a'+seed)), 32)))
}

func decode(t *testing.T, part string, out any) {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
}

func TestIssue_VerifiesAgainstJWKS(t *testing.T) {
	b := New("https://studio.example.com/", "https://console.example.com/app-login", seedKey(0), 12*time.Hour)
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	tok, exp, err := b.Issue(ports.Caller{Username: "alice", Groups: []string{"team-a"}}, "c1/ns1/shop", "state-abcdefghijklmnopqrstuv", now)
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Equal(now.Add(12 * time.Hour)) {
		t.Fatalf("expires %v", exp)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("token %q", tok)
	}
	var jwks struct {
		Keys []struct{ Kty, Crv, X, Kid, Alg, Use string }
	}
	if err := json.Unmarshal(b.JWKS(), &jwks); err != nil || len(jwks.Keys) != 1 {
		t.Fatalf("jwks %s %v", b.JWKS(), err)
	}
	k := jwks.Keys[0]
	if k.Kty != "OKP" || k.Crv != "Ed25519" || k.Alg != "EdDSA" || k.Use != "sig" || k.Kid == "" {
		t.Fatalf("key %+v", k)
	}
	pub, _ := base64.RawURLEncoding.DecodeString(k.X)
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if !ed25519.Verify(ed25519.PublicKey(pub), []byte(parts[0]+"."+parts[1]), sig) {
		t.Fatal("signature does not verify against the JWKS key")
	}
	var hdr map[string]string
	decode(t, parts[0], &hdr)
	if hdr["alg"] != "EdDSA" || hdr["typ"] != "JWT" || hdr["kid"] != k.Kid {
		t.Fatalf("header %v", hdr)
	}
	var cl struct {
		Iss, Aud, Sub, Nonce, Jti string
		Groups                    []string
		Iat, Exp                  int64
	}
	decode(t, parts[1], &cl)
	if cl.Iss != "https://studio.example.com" || cl.Aud != "c1/ns1/shop" || cl.Sub != "alice" || len(cl.Groups) != 1 || cl.Groups[0] != "team-a" ||
		cl.Nonce != "state-abcdefghijklmnopqrstuv" || cl.Exp-cl.Iat != 43200 || len(cl.Jti) != 32 {
		t.Fatalf("claims %+v", cl)
	}
}

func TestNew_KeyRequiredAndEd25519(t *testing.T) {
	if _, err := ParseKey(""); err == nil {
		t.Fatal("empty key accepted")
	}
	rk, _ := rsa.GenerateKey(rand.Reader, 2048)
	if _, err := ParseKey(pemKey(t, rk)); err == nil || !strings.Contains(err.Error(), "Ed25519") {
		t.Fatalf("RSA key: %v", err)
	}
	k, err := ParseKey(pemKey(t, seedKey(1)))
	if err != nil || !k.Equal(seedKey(1)) {
		t.Fatalf("ed25519: %v", err)
	}
	if _, err := sessionTTL("25h"); err == nil {
		t.Fatal("sessionTTL over 24h accepted")
	}
	if ttl, err := sessionTTL(""); err != nil || ttl != 12*time.Hour {
		t.Fatalf("default ttl %v %v", ttl, err)
	}
}

// TestSDKFixture writes (with -update) or checks the token the SDK's tests
// verify, so the SDK is tested against this signer.
func TestSDKFixture(t *testing.T) {
	const file = "../../../../sdk/test/fixtures/broker.json"
	b := New("https://studio.example.com", "https://console.example.com/app-login", seedKey(2), 100*365*24*time.Hour)
	if *update {
		tok, _, err := b.Issue(ports.Caller{Username: "alice", Groups: []string{"team-a"}}, "c1/ns1/shop", "n0nce-for-the-sdk-fixture-0001",
			time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		out, _ := json.MarshalIndent(map[string]any{"jwks": json.RawMessage(b.JWKS()), "token": tok, "issuer": "https://studio.example.com",
			"appId": "c1/ns1/shop", "nonce": "n0nce-for-the-sdk-fixture-0001"}, "", "  ")
		if err := os.WriteFile(file, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		JWKS  json.RawMessage `json:"jwks"`
		Token string          `json:"token"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	var a, c any
	_ = json.Unmarshal(fx.JWKS, &a)
	_ = json.Unmarshal(b.JWKS(), &c)
	ab, _ := json.Marshal(a)
	cb, _ := json.Marshal(c)
	if string(ab) != string(cb) {
		t.Fatal("fixture JWKS is not this signer's; run with -update")
	}
	parts := strings.Split(fx.Token, ".")
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	pub, ok := seedKey(2).Public().(ed25519.PublicKey)
	if !ok {
		t.Fatal("seed key has no ed25519 public key")
	}
	if !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		t.Fatal("fixture token does not verify")
	}
}

// App users log in on the RCS console's /app-login (studio has no UI); the
// tokens stay studio's, so the issuer and JWKS stay on studio's URL.
func TestAppEnv_LoginOnTheConsole(t *testing.T) {
	b := New("https://studio.example.com/", "https://console.example.com/app-login", seedKey(0), time.Hour)
	env := map[string]string{}
	for _, e := range b.AppEnv(ports.RepoRef{}) {
		env[e.Name] = e.Value
	}
	if env["RCS_AUTH_LOGIN_URL"] != "https://console.example.com/app-login" || env["RCS_AUTH_ISSUER"] != "https://studio.example.com" ||
		env["RCS_AUTH_JWKS_URL"] != "https://studio.example.com/.well-known/jwks.json" {
		t.Fatalf("%v", env)
	}
}
