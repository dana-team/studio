package ports

import (
	"context"
	"errors"
)

// Branch names (spec D7).
const (
	BranchMain  = "main"
	BranchDraft = "studio/draft"
)

var (
	ErrBranchNotFound = errors.New("branch not found")
	ErrBaseMoved      = errors.New("branch moved since it was read")
	ErrMergeConflict  = errors.New("merge conflict")
)

// Author is the user a commit is authored as.
type Author struct {
	Username string
	Name     string
	Email    string
}

// Repo is an app's git repository.
type Repo struct {
	Ref      RepoRef
	CloneURL string
	WebURL   string
}

// MergeResult is a merge's commit and the paths that conflicted.
type MergeResult struct {
	SHA       string
	Conflicts []string
}

// GitProvider hosts app repositories.
type GitProvider interface {
	// EnsureRepo creates the repo (and its groups) if needed; created reports whether it did.
	EnsureRepo(ctx context.Context, ref RepoRef) (repo Repo, created bool, err error)
	// ReadTree returns every file of branch and its head commit.
	ReadTree(ctx context.Context, repo Repo, branch string) (FileTree, string, error)
	// Commit applies changes on branch, whose head must still be base ("" for a new branch).
	// Changes that leave the branch's tree as it is make no commit: base is returned.
	Commit(ctx context.Context, repo Repo, branch, base string, changes Changes, author Author, message string) (string, error)
	// Merge merges from into into. With allowConflicts, conflicting files are committed with markers.
	Merge(ctx context.Context, repo Repo, from, into string, author Author, message string, allowConflicts bool) (MergeResult, error)
	// CreateBranch creates name at from's head; it does nothing when name exists.
	CreateBranch(ctx context.Context, repo Repo, name, from string) error
}

// SyncReport says what an access sync changed.
type SyncReport struct {
	Added    []string
	Removed  []string
	Updated  []string
	Skipped  []string
	Warnings []string
}

// AccessSync makes the app repo's group membership match the namespace (spec D10).
type AccessSync interface {
	Sync(ctx context.Context, caller Caller, ref RepoRef) (SyncReport, error)
}
