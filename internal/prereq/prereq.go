// Package prereq checks and fixes what a namespace needs before studio can
// build and run apps in it, always as the caller.
package prereq

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/dana-team/capp-backend/pkg/api/cfunc"
	"github.com/dana-team/capp-backend/pkg/api/secrets"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
)

// IDs of the two Secret prerequisites.
const (
	idRegistrySecret = "registry-secret"
	idGitSecret      = "git-secret"
)

// Statuses.
const (
	OK      = "ok"
	Missing = "missing"
	Info    = "info"
)

// Item is one prerequisite.
type Item struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Fixable bool   `json:"fixable"`
}

// Checker checks and fixes prerequisites.
type Checker struct {
	backend *cappbackend.Client
	creds   ports.CredentialProvider
	cfg     *config.Config
}

// New returns a checker.
func New(backend *cappbackend.Client, creds ports.CredentialProvider, cfg *config.Config) *Checker {
	return &Checker{backend: backend, creds: creds, cfg: cfg}
}

// message is what the caller sees for a capp-backend error.
func message(err error) string {
	var be *cappbackend.Error
	if errors.As(err, &be) && be.Message != "" {
		return be.Message
	}
	return err.Error()
}

// Check reports every prerequisite. Only an expired or missing token is an error.
func (c *Checker) Check(ctx context.Context, caller ports.Caller, cluster, ns string) ([]Item, error) {
	refs := c.creds.Refs()
	var items []Item
	names, err := c.backend.SecretNames(ctx, caller, cluster, ns)
	if cappbackend.IsUnauthorized(err) {
		return nil, err
	}
	for _, s := range []struct{ id, name, what string }{
		{idRegistrySecret, refs.Registry, "image registry credential"},
		{idGitSecret, refs.Git, "git clone credential"},
	} {
		switch {
		case err != nil:
			items = append(items, Item{ID: s.id, Status: Missing, Message: "cannot list secrets: " + message(err)})
		case slices.Contains(names, s.name):
			items = append(items, Item{ID: s.id, Status: OK, Message: fmt.Sprintf("Secret %s (%s) exists", s.name, s.what)})
		default:
			items = append(items, Item{ID: s.id, Status: Missing, Fixable: true, Message: fmt.Sprintf("Secret %s (%s) is missing", s.name, s.what)})
		}
	}

	pool := Item{ID: "cfunc-pool"}
	_, err = c.backend.GetPool(ctx, caller, cluster, ns, c.cfg.Cfunc.Pool)
	switch {
	case cappbackend.IsUnauthorized(err):
		return nil, err
	case err == nil:
		pool.Status, pool.Message = OK, fmt.Sprintf("cfunc pool %s exists", c.cfg.Cfunc.Pool)
	case cappbackend.IsNotFound(err):
		pool.Status, pool.Fixable = Missing, true
		pool.Message = fmt.Sprintf("cfunc pool %s (flavor %s) is missing", c.cfg.Cfunc.Pool, c.cfg.Cfunc.Flavor)
	default:
		pool.Status, pool.Message = Missing, "cannot read the cfunc pool: "+message(err)
	}
	items = append(items, pool)

	nfs := Item{ID: "nfs", Status: Info, Message: "NFS is not configured in studio: apps cannot be published"}
	if c.cfg.NFS.Server != "" {
		nfs.Message = fmt.Sprintf("app data on NFS %s:%s", c.cfg.NFS.Server, c.cfg.NFS.ExportPath)
	}
	items = append(items, nfs)

	quota := Item{ID: "quota", Status: Info}
	n, err := c.backend.GetNamespace(ctx, caller, cluster, ns)
	switch {
	case cappbackend.IsUnauthorized(err):
		return nil, err
	case err != nil:
		quota.Message = "cannot read the namespace: " + message(err)
	case n.Quota == nil:
		quota.Message = "the namespace has no quota"
	default:
		q, used := n.Quota, n.Quota.Used
		if used == nil {
			quota.Message = fmt.Sprintf("quota cpu %s, memory %s", q.CPU, q.Memory)
			break
		}
		quota.Message = fmt.Sprintf("used/quota: cpu %s/%s, memory %s/%s", used.CPU, q.CPU, used.Memory, q.Memory)
		if q.Pods != nil && used.Pods != nil {
			quota.Message += fmt.Sprintf(", pods %d/%d", *used.Pods, *q.Pods)
		}
	}
	items = append(items, quota)
	return items, nil
}

// Fix creates the missing fixable items as the caller and reports the result.
// An existing Secret is never overwritten; one failure does not stop the others.
func (c *Checker) Fix(ctx context.Context, caller ports.Caller, cluster, ns string) ([]Item, error) {
	items, err := c.Check(ctx, caller, cluster, ns)
	if err != nil {
		return nil, err
	}
	specs, err := c.creds.NamespaceSecrets(ctx, cluster, ns)
	if err != nil {
		return nil, err
	}
	refs := c.creds.Refs()
	secretFor := map[string]string{idRegistrySecret: refs.Registry, idGitSecret: refs.Git}
	for i := range items {
		it := &items[i]
		if it.Status != Missing || !it.Fixable {
			continue
		}
		var err error
		switch it.ID {
		case idRegistrySecret, idGitSecret:
			i := slices.IndexFunc(specs, func(s ports.SecretSpec) bool { return s.Name == secretFor[it.ID] })
			if i < 0 {
				return nil, fmt.Errorf("credential provider has no Secret %s", secretFor[it.ID])
			}
			s := specs[i]
			_, err = c.backend.CreateSecret(ctx, caller, cluster, ns, secrets.SecretRequest{Name: s.Name, Type: s.Type, Data: s.Data})
			if err == nil || cappbackend.IsConflict(err) {
				it.Status, it.Fixable, it.Message = OK, false, fmt.Sprintf("Secret %s created", s.Name)
				err = nil
			}
		case "cfunc-pool":
			one := 1
			_, err = c.backend.CreatePool(ctx, caller, cluster, ns, cfunc.PoolRequest{Name: c.cfg.Cfunc.Pool, Flavor: c.cfg.Cfunc.Flavor, PoolSize: &one})
			if err == nil || cappbackend.IsConflict(err) {
				it.Status, it.Fixable, it.Message = OK, false, fmt.Sprintf("cfunc pool %s created", c.cfg.Cfunc.Pool)
				err = nil
			}
		}
		if cappbackend.IsUnauthorized(err) {
			return nil, err
		}
		if err != nil {
			it.Message = "could not create: " + message(err)
		}
	}
	return items, nil
}
