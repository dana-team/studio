// Package broker points generated apps at studio's login broker (spec D11;
// plan 4 serves the endpoints).
package broker

import (
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

func init() {
	registry.Register("appAuth", "broker", func(d registry.Deps, _ yaml.Node) (ports.AppAuthProvider, error) {
		return New(d.Config.PublicURL), nil
	})
}

// Broker implements ports.AppAuthProvider.
type Broker struct{ publicURL string }

func New(publicURL string) *Broker { return &Broker{publicURL: strings.TrimRight(publicURL, "/")} }

// AppEnv is the same for every app: the broker identifies the app by the
// callback it is sent back to.
func (b *Broker) AppEnv(ports.RepoRef) []ports.EnvVar {
	return []ports.EnvVar{
		{Name: "RCS_AUTH_ISSUER", Value: b.publicURL},
		{Name: "RCS_AUTH_JWKS_URL", Value: b.publicURL + "/.well-known/jwks.json"},
		{Name: "RCS_AUTH_LOGIN_URL", Value: b.publicURL + "/app-login"},
	}
}

var _ ports.AppAuthProvider = (*Broker)(nil)
