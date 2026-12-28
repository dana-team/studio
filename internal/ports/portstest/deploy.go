package portstest

import (
	"context"
	"sync"

	"github.com/dana-team/studio/internal/ports"
)

// Builder records builds; Statuses is what Status returns next (the last repeats).
type Builder struct {
	mu       sync.Mutex
	Specs    []ports.BuildSpec
	Statuses []ports.BuildStatus
	Err      error
	CheckErr error
	// Removed lists Remove calls; RemoveErr is what Remove returns.
	Removed   []ports.BuildSpec
	RemoveErr error
}

func (b *Builder) Check(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.CheckErr
}

func (b *Builder) Ensure(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Specs = append(b.Specs, s)
	return b.Err
}

func (b *Builder) Status(ctx context.Context, c ports.Caller, ref ports.RepoRef) (ports.BuildStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.Statuses) == 0 {
		return ports.BuildStatus{}, ports.ErrNotFound
	}
	s := b.Statuses[0]
	if len(b.Statuses) > 1 {
		b.Statuses = b.Statuses[1:]
	}
	return s, nil
}

// Remove records the build it removes; RemoveErr is what it returns.
func (b *Builder) Remove(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Removed = append(b.Removed, s)
	return b.RemoveErr
}

// Runtime records deploys; Statuses is what Status returns next (the last repeats).
type Runtime struct {
	mu       sync.Mutex
	Deploys  []ports.Deploy
	Checked  []ports.Deploy
	Statuses []ports.RuntimeStatus
	Err      error
	CheckErr error
	// Partial is the functions Apply reports with Err.
	Partial []string
	// Removed lists Remove calls; RemoveErr is what Remove returns.
	Removed   []ports.Deploy
	RemoveErr error
}

func (r *Runtime) Remove(ctx context.Context, c ports.Caller, d ports.Deploy) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Removed = append(r.Removed, d)
	return r.RemoveErr
}

func (r *Runtime) Check(ctx context.Context, c ports.Caller, d ports.Deploy) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Checked = append(r.Checked, d)
	return r.CheckErr
}

func (r *Runtime) Apply(ctx context.Context, c ports.Caller, d ports.Deploy) (ports.DeployResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Deploys = append(r.Deploys, d)
	if r.Err != nil {
		return ports.DeployResult{Functions: r.Partial}, r.Err
	}
	var names []string
	for _, f := range d.Manifest.Spec.Functions {
		names = append(names, f.Name)
	}
	return ports.DeployResult{Functions: names, URL: "https://" + d.Ref.App + ".apps.example.com"}, nil
}

func (r *Runtime) Status(ctx context.Context, c ports.Caller, ref ports.RepoRef) (ports.RuntimeStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.Statuses) == 0 {
		return ports.RuntimeStatus{}, ports.ErrNotFound
	}
	s := r.Statuses[0]
	if len(r.Statuses) > 1 {
		r.Statuses = r.Statuses[1:]
	}
	return s, nil
}

// Credentials names the shared credential Secrets.
type Credentials struct{}

func (Credentials) NamespaceSecrets(ctx context.Context, cluster, ns string) ([]ports.SecretSpec, error) {
	return nil, nil
}
func (Credentials) Refs() ports.CredentialRefs {
	return ports.CredentialRefs{Registry: "studio-registry", Git: "studio-git"}
}

var (
	_ ports.Builder            = (*Builder)(nil)
	_ ports.Runtime            = (*Runtime)(nil)
	_ ports.CredentialProvider = Credentials{}
)
