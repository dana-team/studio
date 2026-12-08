// Package namespacegitlab makes an app repo's GitLab group membership match
// who may use the namespace in capp-backend (spec D10).
package namespacegitlab

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/adapters/git/gitlab"
	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

// Sync implements ports.AccessSync over the namespace group
// <rootGroup>/<cluster>/<namespace>, which holds the namespace's app repos.
type Sync struct {
	backend *cappbackend.Client
	git     *gitlab.Provider
}

// New returns the access sync.
func New(backend *cappbackend.Client, git *gitlab.Provider) *Sync {
	return &Sync{backend: backend, git: git}
}

func init() {
	registry.Register("accessSync", "namespace-gitlab", func(d registry.Deps, _ yaml.Node) (ports.AccessSync, error) {
		g, ok := d.Git.(*gitlab.Provider)
		if !ok {
			return nil, errors.New("accessSync namespace-gitlab needs the git driver gitlab")
		}
		return New(d.Backend, g), nil
	})
}

// levels maps a backend-policy role to a GitLab access level.
var levels = map[string]int{"editor": gitlab.Developer, "viewer": gitlab.Reporter}

// Sync reads the namespace as the caller and sets the group's direct members:
// Kubernetes-mode users and backend-policy editors become Developers, viewers
// Reporters. Members not in the namespace are removed, except keepMembers.
// When capp-backend does not report membership, nothing changes.
func (s *Sync) Sync(ctx context.Context, caller ports.Caller, ref ports.RepoRef) (ports.SyncReport, error) {
	var rep ports.SyncReport
	ns, err := s.backend.GetNamespace(ctx, caller, ref.Cluster, ref.Namespace)
	if err != nil {
		return rep, err
	}
	opts := s.git.Options()
	group := s.git.GroupPath(ref.Cluster, ref.Namespace)

	want := map[string]int{}
	switch {
	case ns.Bindings != nil:
		for _, b := range *ns.Bindings {
			lvl, ok := levels[b.Role]
			if !ok {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("binding %s %s has unknown role %q", b.Kind, b.Name, b.Role))
				continue
			}
			switch b.Kind {
			case "User":
				want[b.Name] = max(want[b.Name], lvl)
			case "Group":
				if opts.GroupSharePrefix == "" {
					rep.Skipped = append(rep.Skipped, "group:"+b.Name)
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("group %s not shared: git.options.groupSharePrefix is not set", b.Name))
					continue
				}
				if err := s.git.ShareGroup(ctx, group, opts.GroupSharePrefix+"/"+b.Name, lvl); err != nil {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("group %s not shared: %v", b.Name, err))
				}
			}
		}
	case ns.Users != nil:
		for _, u := range *ns.Users {
			want[u] = gitlab.Developer
		}
	default:
		rep.Warnings = append(rep.Warnings, "capp-backend did not report the namespace's members; GitLab access left unchanged")
		return rep, nil
	}

	members, err := s.git.GroupMembers(ctx, group)
	if err != nil {
		return rep, err
	}
	have := map[string]gitlab.Member{}
	for _, m := range members {
		have[m.Username] = m
	}
	names := make([]string, 0, len(want))
	for u := range want {
		names = append(names, u)
	}
	slices.Sort(names)
	for _, u := range names {
		lvl := want[u]
		if m, ok := have[u]; ok {
			if m.AccessLevel != lvl && !slices.Contains(opts.KeepMembers, u) {
				if err := s.git.SetMember(ctx, group, m.ID, lvl, true); err != nil {
					return rep, err
				}
				rep.Updated = append(rep.Updated, u)
			}
			continue
		}
		id, found, err := s.git.UserID(ctx, u)
		if err != nil {
			return rep, err
		}
		if !found {
			rep.Skipped = append(rep.Skipped, u)
			continue
		}
		if err := s.git.SetMember(ctx, group, id, lvl, false); err != nil {
			return rep, err
		}
		rep.Added = append(rep.Added, u)
	}
	slices.SortFunc(members, func(a, b gitlab.Member) int { return strings.Compare(a.Username, b.Username) })
	for _, m := range members {
		if _, ok := want[m.Username]; ok || slices.Contains(opts.KeepMembers, m.Username) {
			continue
		}
		if err := s.git.RemoveMember(ctx, group, m.ID); err != nil {
			return rep, err
		}
		rep.Removed = append(rep.Removed, m.Username)
	}
	return rep, nil
}

var _ ports.AccessSync = (*Sync)(nil)
