// Package ports declares the interfaces studio's core depends on (spec D3).
// Adapters implement them; the core never imports an adapter.
package ports

import "fmt"

// Caller is the logged-in user, with the capp-backend token studio forwards
// on every interactive call (spec D2).
type Caller struct {
	Token    string
	Username string
	Groups   []string
}

// RepoRef names an app: a repo in GitLab, a set of resources in a namespace.
type RepoRef struct {
	Cluster   string
	Namespace string
	App       string
}

// ID is the app id, <cluster>/<namespace>/<app>.
func (r RepoRef) ID() string { return fmt.Sprintf("%s/%s/%s", r.Cluster, r.Namespace, r.App) }

// FileTree maps a POSIX path relative to the repo root to its content.
type FileTree map[string][]byte

// Changes are writes and deletions to apply on top of a tree.
type Changes struct {
	Write  FileTree
	Delete []string
}

// EnvVar is a plain environment variable.
type EnvVar struct {
	Name  string
	Value string
}
