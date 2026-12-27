// Package portstest has in-memory fakes of studio's ports for tests.
package portstest

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"

	"github.com/dana-team/studio/internal/ports"
)

// Branch is a fake branch: its head commit and tree.
type Branch struct {
	Head string
	Tree ports.FileTree
}

// Commit records one commit made through the fake.
type Commit struct {
	Repo    string
	Branch  string
	SHA     string
	Author  ports.Author
	Message string
	Changes ports.Changes
}

// Git is an in-memory GitProvider. Repos are keyed by RepoRef.ID().
type Git struct {
	mu        sync.Mutex
	Repos     map[string]map[string]*Branch
	Commits   []Commit
	n         int
	EnsureErr error
	// Conflicts, when set, are the files Merge reports as conflicting.
	Conflicts []string
	// MergeErr, when set, is what Merge returns (e.g. ErrBaseMoved).
	MergeErr error
	// BeforeMerge, when set, runs at the start of each Merge.
	BeforeMerge func()
	// BeforeCommit, when set, runs before each commit (to move a branch).
	BeforeCommit func(repo, branch string)
	treeReads    int
	// Marked holds the repos marked for deletion, by RepoRef.ID().
	Marked map[string]bool
	// Deletes counts DeleteRepo calls; DeleteErr and GoneErr are what
	// DeleteRepo and RepoGone return when set.
	Deletes   int
	DeleteErr error
	GoneErr   error
	// AfterDelete, when set, runs at the end of each successful DeleteRepo.
	AfterDelete func()
	// ids are the repos' host ids, by RepoRef.ID(); each new repo gets the
	// next number.
	ids    map[string]string
	nextID int
}

// Reads counts ReadTree calls.
func (g *Git) Reads() int { g.mu.Lock(); defer g.mu.Unlock(); return g.treeReads }

func NewGit() *Git {
	return &Git{Repos: map[string]map[string]*Branch{}, Marked: map[string]bool{}, ids: map[string]string{}, nextID: 1000}
}

func (g *Git) repo(r ports.Repo) (map[string]*Branch, error) {
	b, ok := g.Repos[r.Ref.ID()]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return b, nil
}

func (g *Git) EnsureRepo(ctx context.Context, ref ports.RepoRef) (ports.Repo, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.EnsureErr != nil {
		return ports.Repo{}, false, g.EnsureErr
	}
	repo := ports.Repo{Ref: ref, CloneURL: "https://git.example.com/" + ref.ID() + ".git", WebURL: "https://git.example.com/" + ref.ID()}
	if g.Marked[ref.ID()] {
		return ports.Repo{}, false, ports.ErrRepoPendingDeletion
	}
	if _, ok := g.Repos[ref.ID()]; ok {
		repo.ID = g.ids[ref.ID()]
		return repo, false, nil
	}
	g.Repos[ref.ID()] = map[string]*Branch{}
	g.nextID++
	g.ids[ref.ID()] = strconv.Itoa(g.nextID)
	repo.ID = g.ids[ref.ID()]
	return repo, true, nil
}

// SetBranch puts a branch in a repo, creating the repo.
func (g *Git) SetBranch(ref ports.RepoRef, branch string, tree ports.FileTree) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.Repos[ref.ID()] == nil {
		g.Repos[ref.ID()] = map[string]*Branch{}
	}
	g.n++
	sha := fmt.Sprintf("sha%d", g.n)
	g.Repos[ref.ID()][branch] = &Branch{Head: sha, Tree: maps.Clone(tree)}
	return sha
}

// Branch returns a copy of a branch, or nil.
func (g *Git) Branch(ref ports.RepoRef, branch string) *Branch {
	g.mu.Lock()
	defer g.mu.Unlock()
	b := g.Repos[ref.ID()][branch]
	if b == nil {
		return nil
	}
	return &Branch{Head: b.Head, Tree: maps.Clone(b.Tree)}
}

func (g *Git) ReadTree(ctx context.Context, r ports.Repo, branch string) (ports.FileTree, string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.treeReads++
	bs, err := g.repo(r)
	if err != nil {
		return nil, "", err
	}
	b, ok := bs[branch]
	if !ok {
		return nil, "", ports.ErrBranchNotFound
	}
	return maps.Clone(b.Tree), b.Head, nil
}

func (g *Git) Commit(ctx context.Context, r ports.Repo, branch, base string, ch ports.Changes, a ports.Author, msg string) (string, error) {
	if g.BeforeCommit != nil {
		g.BeforeCommit(r.Ref.ID(), branch)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	bs, err := g.repo(r)
	if err != nil {
		return "", err
	}
	b, ok := bs[branch]
	switch {
	case !ok && base != "":
		return "", ports.ErrBranchNotFound
	case ok && b.Head != base:
		return "", ports.ErrBaseMoved
	case !ok:
		b = &Branch{Tree: ports.FileTree{}}
		bs[branch] = b
	}
	tree := maps.Clone(b.Tree)
	maps.Copy(tree, ch.Write)
	for _, p := range ch.Delete {
		delete(tree, p)
	}
	if ok && maps.EqualFunc(tree, b.Tree, bytes.Equal) {
		return b.Head, nil
	}
	g.n++
	b.Head, b.Tree = fmt.Sprintf("sha%d", g.n), tree
	g.Commits = append(g.Commits, Commit{Repo: r.Ref.ID(), Branch: branch, SHA: b.Head, Author: a, Message: msg, Changes: ch})
	return b.Head, nil
}

func (g *Git) Merge(ctx context.Context, r ports.Repo, from, into string, a ports.Author, msg string, allowConflicts bool) (ports.MergeResult, error) {
	if g.BeforeMerge != nil {
		g.BeforeMerge()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	bs, err := g.repo(r)
	if err != nil {
		return ports.MergeResult{}, err
	}
	f, t := bs[from], bs[into]
	if f == nil || t == nil {
		return ports.MergeResult{}, ports.ErrBranchNotFound
	}
	if g.MergeErr != nil {
		return ports.MergeResult{}, g.MergeErr
	}
	if len(g.Conflicts) > 0 && !allowConflicts {
		return ports.MergeResult{Conflicts: g.Conflicts}, ports.ErrMergeConflict
	}
	tree := maps.Clone(t.Tree)
	maps.Copy(tree, f.Tree)
	for _, p := range g.Conflicts {
		tree[p] = []byte("<<<<<<< " + into + "\n" + string(t.Tree[p]) + "=======\n" + string(f.Tree[p]) + ">>>>>>> " + from + "\n")
	}
	g.n++
	t.Head, t.Tree = fmt.Sprintf("sha%d", g.n), tree
	return ports.MergeResult{SHA: t.Head, Conflicts: g.Conflicts}, nil
}

func (g *Git) CreateBranch(ctx context.Context, r ports.Repo, name, from string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	bs, err := g.repo(r)
	if err != nil {
		return err
	}
	if _, ok := bs[name]; ok {
		return nil
	}
	f, ok := bs[from]
	if !ok {
		return ports.ErrBranchNotFound
	}
	bs[name] = &Branch{Head: f.Head, Tree: maps.Clone(f.Tree)}
	return nil
}

// AuthorFor gives every user a name and a noreply address.
func (g *Git) AuthorFor(ctx context.Context, username string) (ports.Author, error) {
	return ports.Author{Username: username, Name: "User " + username, Email: username + "@users.noreply.git.example.com"}, nil
}

// DeleteRepo marks the repo for deletion; its id is "id:" + RepoRef.ID().
func (g *Git) DeleteRepo(ctx context.Context, r ports.Repo) (ports.RepoDeletion, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Deletes++
	if g.DeleteErr != nil {
		return ports.RepoDeletion{}, g.DeleteErr
	}
	if _, ok := g.Repos[r.Ref.ID()]; !ok {
		return ports.RepoDeletion{}, ports.ErrNotFound
	}
	g.Marked[r.Ref.ID()] = true
	if g.AfterDelete != nil {
		g.AfterDelete()
	}
	return ports.RepoDeletion{ID: "id:" + r.Ref.ID()}, nil
}

// MarkRepoAgain marks a repo that Restore unmarked; a removed repo gives
// ErrNotFound.
func (g *Git) MarkRepoAgain(ctx context.Context, d ports.RepoDeletion) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.GoneErr != nil {
		return false, g.GoneErr
	}
	id := strings.TrimPrefix(d.ID, "id:")
	if _, ok := g.Repos[id]; !ok {
		return false, ports.ErrNotFound
	}
	if g.Marked[id] {
		return false, nil
	}
	g.Deletes++
	g.Marked[id] = true
	return true, nil
}

// Restore is someone restoring a marked repo on the git host.
func (g *Git) Restore(ref ports.RepoRef) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.Marked, ref.ID())
}

// RepoGone reports whether Remove has removed the repo.
func (g *Git) RepoGone(ctx context.Context, d ports.RepoDeletion) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.GoneErr != nil {
		return false, g.GoneErr
	}
	_, ok := g.Repos[strings.TrimPrefix(d.ID, "id:")]
	return !ok, nil
}

// Remove is the git host removing a repo once its deletion delay is over.
func (g *Git) Remove(ref ports.RepoRef) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.Repos, ref.ID())
	delete(g.Marked, ref.ID())
	delete(g.ids, ref.ID())
}

var _ ports.GitProvider = (*Git)(nil)

// AccessSync records syncs and returns Report or Err.
type AccessSync struct {
	mu     sync.Mutex
	Report ports.SyncReport
	Err    error
	Calls  []ports.RepoRef
	// Callers is the caller of each Sync.
	Callers []ports.Caller
}

func (a *AccessSync) Sync(ctx context.Context, c ports.Caller, ref ports.RepoRef) (ports.SyncReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Calls = append(a.Calls, ref)
	a.Callers = append(a.Callers, c)
	return a.Report, a.Err
}
