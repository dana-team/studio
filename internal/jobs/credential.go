package jobs

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
)

// Credential is studio's own capp-backend identity, used by the background
// jobs and by nothing else (spec D2, D14): no interactive route reaches it.
type Credential interface {
	Caller(ctx context.Context) (ports.Caller, error)
}

// Backend is what the credentials need from capp-backend.
type Backend interface {
	WhoAmI(ctx context.Context, token string) (cappbackend.WhoAmIResponse, error)
	PasswordLogin(ctx context.Context, username, password string) (cappbackend.TokenPair, error)
}

// reloginBefore: a password login is renewed this long before it expires.
const reloginBefore = time.Minute

type staticToken struct {
	token   string
	backend Backend

	mu     sync.Mutex
	caller *ports.Caller
}

// StaticToken is a long-lived token, such as a ServiceAccount's. Its
// identity is resolved through whoami once, on first use.
func StaticToken(token string, b Backend) Credential {
	return &staticToken{token: token, backend: b}
}

func (s *staticToken) Caller(ctx context.Context) (ports.Caller, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.caller != nil {
		return *s.caller, nil
	}
	who, err := s.backend.WhoAmI(ctx, s.token)
	if err != nil {
		return ports.Caller{}, err
	}
	s.caller = &ports.Caller{Token: s.token, Username: who.Username, Groups: who.Groups}
	return *s.caller, nil
}

// PasswordCredential logs a service user in through capp-backend and logs
// in again shortly before the token expires.
type PasswordCredential struct {
	user, password string
	backend        Backend
	// Now is the clock (tests).
	Now func() time.Time

	mu      sync.Mutex
	caller  ports.Caller
	expires time.Time
}

// PasswordLogin is a service user with a password (capp-backend's ldap or
// openshift login).
func PasswordLogin(user, password string, b Backend) *PasswordCredential {
	return &PasswordCredential{user: user, password: password, backend: b, Now: time.Now}
}

func (p *PasswordCredential) Caller(ctx context.Context) (ports.Caller, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.caller.Token != "" && p.Now().Before(p.expires.Add(-reloginBefore)) {
		return p.caller, nil
	}
	tp, err := p.backend.PasswordLogin(ctx, p.user, p.password)
	if err != nil {
		return ports.Caller{}, err
	}
	who, err := p.backend.WhoAmI(ctx, tp.AccessToken)
	if err != nil {
		return ports.Caller{}, err
	}
	p.caller = ports.Caller{Token: tp.AccessToken, Username: who.Username, Groups: who.Groups}
	p.expires = tp.ExpiresAt
	return p.caller, nil
}

// FromEnv reads the jobs' settings: the job endpoint's token
// (STUDIO_JOBS_TOKEN) and the service credential (STUDIO_SERVICE_TOKEN, or
// jobs.serviceUser with STUDIO_SERVICE_PASSWORD). Without the jobs token the
// jobs are off and both results are empty; with it, a missing credential is
// an error.
func FromEnv(cfg *config.Config, b Backend) (string, Credential, error) {
	env := cfg.Env
	if env == nil {
		env = func(string) string { return "" }
	}
	token := env("STUDIO_JOBS_TOKEN")
	if token == "" {
		return "", nil, nil
	}
	if t := env("STUDIO_SERVICE_TOKEN"); t != "" {
		return token, StaticToken(t, b), nil
	}
	if cfg.Jobs.ServiceUser != "" && env("STUDIO_SERVICE_PASSWORD") != "" {
		return token, PasswordLogin(cfg.Jobs.ServiceUser, env("STUDIO_SERVICE_PASSWORD"), b), nil
	}
	return "", nil, errors.New("jobs: STUDIO_JOBS_TOKEN is set, so studio needs its service credential: " +
		"STUDIO_SERVICE_TOKEN, or jobs.serviceUser with STUDIO_SERVICE_PASSWORD")
}
