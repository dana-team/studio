// Package broker is studio's login broker for generated apps (spec D11): it
// points apps at studio and signs the tokens studio's /app-login hands them.
package broker

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

func init() {
	registry.Register("appAuth", "broker", func(d registry.Deps, n yaml.Node) (ports.AppAuthProvider, error) {
		var o struct {
			SessionTTL string `yaml:"sessionTTL"`
		}
		if err := n.Decode(&o); err != nil {
			return nil, fmt.Errorf("appAuth.options: %w", err)
		}
		ttl, err := sessionTTL(o.SessionTTL)
		if err != nil {
			return nil, err
		}
		key, err := ParseKey(d.Config.Env("STUDIO_APP_AUTH_KEY"))
		if err != nil {
			return nil, err
		}
		return New(d.Config.PublicURL, d.Config.AppLoginURL(), key, ttl), nil
	})
}

// Broker implements ports.AppAuthProvider and ports.LoginBroker.
type Broker struct {
	publicURL string
	// loginURL is the console's /app-login, where app users log in.
	loginURL string
	key      ed25519.PrivateKey
	kid      string
	ttl      time.Duration
	jwks     []byte
}

func New(publicURL, loginURL string, key ed25519.PrivateKey, ttl time.Duration) *Broker {
	pub, _ := key.Public().(ed25519.PublicKey)
	b := &Broker{publicURL: strings.TrimRight(publicURL, "/"), loginURL: loginURL, key: key, kid: keyID(pub), ttl: ttl}
	x, _ := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "OKP", "crv": "Ed25519", "x": b64raw(pub), "kid": b.kid, "alg": "EdDSA", "use": "sig",
	}}})
	b.jwks = x
	return b
}

// JWKS is the public key set apps verify tokens with.
func (b *Broker) JWKS() []byte { return b.jwks }

// Issue signs a login token for one app (aud) and one login attempt (nonce).
func (b *Broker) Issue(user ports.Caller, appID, nonce string, now time.Time) (string, time.Time, error) {
	jti, err := newJTI()
	if err != nil {
		return "", time.Time{}, err
	}
	groups := user.Groups
	if groups == nil {
		groups = []string{}
	}
	exp := now.Add(b.ttl)
	tok, err := sign(map[string]string{"alg": "EdDSA", "typ": "JWT", "kid": b.kid}, map[string]any{
		"iss": b.publicURL, "aud": appID, "sub": user.Username, "groups": groups, "nonce": nonce,
		"iat": now.Unix(), "exp": exp.Unix(), "jti": jti,
	}, b.key)
	return tok, exp, err
}

// AppEnv is the same for every app: the broker identifies the app by the
// callback it is sent back to.
func (b *Broker) AppEnv(ports.RepoRef) []ports.EnvVar {
	return []ports.EnvVar{
		{Name: "RCS_AUTH_ISSUER", Value: b.publicURL},
		{Name: "RCS_AUTH_JWKS_URL", Value: b.publicURL + "/.well-known/jwks.json"},
		{Name: "RCS_AUTH_LOGIN_URL", Value: b.loginURL},
	}
}

var (
	_ ports.AppAuthProvider = (*Broker)(nil)
	_ ports.LoginBroker     = (*Broker)(nil)
)
