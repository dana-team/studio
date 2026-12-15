package gitlab

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/dana-team/studio/internal/ports"
)

// remoteName is the remote that each working copy fetches from and pushes to.
const remoteName = "origin"

// session is one in-memory copy of a repository: every branch of the remote
// under refs/remotes/origin, and no worktree.
type session struct {
	p *Provider
	r *git.Repository
}

func (p *Provider) auth() transport.AuthMethod {
	return &githttp.BasicAuth{Username: "oauth2", Password: p.token}
}

// redact removes the token, in clear and in the base64 forms an HTTP
// Authorization header carries, from an error's text.
func (p *Provider) redact(err error) error {
	if err == nil || p.token == "" {
		return err
	}
	msg := err.Error()
	for _, s := range []string{
		p.token,
		base64.StdEncoding.EncodeToString([]byte("oauth2:" + p.token)),
		base64.StdEncoding.EncodeToString([]byte(p.token)),
	} {
		msg = strings.ReplaceAll(msg, s, "***")
	}
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}

// OpTimeout bounds one repository operation, fetch to push.
const OpTimeout = 2 * time.Minute

// maxConcurrentOps bounds how many repositories are held in memory at once
// (as capp-backend's cfuncsource does): a fetch is read in full before
// anything else happens.
const maxConcurrentOps = 4

var (
	// ErrBusy: every slot stayed taken until the context ended.
	ErrBusy = errors.New("gitlab: too many repository operations at once")
	// ErrRepoNotFound: the remote has no such repository, or the token cannot read it.
	ErrRepoNotFound = errors.New("gitlab: repository not found or not readable with the studio token")
)

// open takes a slot, applies OpTimeout and fetches every branch. The caller
// must call done when finished, and use the returned context.
func (p *Provider) open(ctx context.Context, repo ports.Repo) (context.Context, *session, func(), error) {
	ctx, cancel := context.WithTimeout(ctx, OpTimeout)
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		cancel()
		return ctx, nil, nil, fmt.Errorf("%w: %w", ErrBusy, ctx.Err())
	}
	done := func() { <-p.slots; cancel() }
	s, err := p.fetch(ctx, repo)
	if err != nil {
		done()
		return ctx, nil, nil, err
	}
	return ctx, s, done, nil
}

func (p *Provider) fetch(ctx context.Context, repo ports.Repo) (*session, error) {
	r, err := git.Init(memory.NewStorage(), nil)
	if err != nil {
		return nil, err
	}
	if _, err := r.CreateRemote(&config.RemoteConfig{Name: remoteName, URLs: []string{repo.CloneURL}}); err != nil {
		return nil, err
	}
	err = r.FetchContext(ctx, &git.FetchOptions{
		RemoteName: remoteName,
		RefSpecs:   []config.RefSpec{"+refs/heads/*:refs/remotes/origin/*"},
		Auth:       p.auth(),
		Tags:       git.NoTags,
	})
	if errors.Is(err, transport.ErrRepositoryNotFound) {
		return nil, fmt.Errorf("%s: %w", repo.CloneURL, ErrRepoNotFound)
	}
	if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) && !errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return nil, fmt.Errorf("git fetch %s: %w", repo.CloneURL, p.redact(err))
	}
	return &session{p: p, r: r}, nil
}

// head is the remote branch's commit, or ErrBranchNotFound.
func (s *session) head(branch string) (*object.Commit, error) {
	ref, err := s.r.Reference(plumbing.NewRemoteReferenceName(remoteName, branch), true)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return nil, fmt.Errorf("%s: %w", branch, ports.ErrBranchNotFound)
	}
	if err != nil {
		return nil, err
	}
	return s.r.CommitObject(ref.Hash())
}

// push moves the remote branch to hash. The remote must still be at the head
// this session read, otherwise the push is refused and ErrBaseMoved returned.
func (s *session) push(ctx context.Context, branch string, hash plumbing.Hash) error {
	local := plumbing.NewBranchReferenceName(branch)
	if err := s.r.Storer.SetReference(plumbing.NewHashReference(local, hash)); err != nil {
		return err
	}
	err := s.r.PushContext(ctx, &git.PushOptions{
		RemoteName: remoteName,
		RefSpecs:   []config.RefSpec{config.RefSpec(local + ":" + local)},
		Auth:       s.p.auth(),
	})
	switch {
	case err == nil, errors.Is(err, git.NoErrAlreadyUpToDate):
		return nil
	case errors.Is(err, git.ErrForceNeeded), strings.Contains(err.Error(), "non-fast-forward"):
		return fmt.Errorf("%s: %w", branch, ports.ErrBaseMoved)
	default:
		return fmt.Errorf("git push %s: %w", branch, s.p.redact(err))
	}
}

// entry is one file of a tree: its blob and mode.
type entry struct {
	hash plumbing.Hash
	mode filemode.FileMode
}

func treeEntries(c *object.Commit) (map[string]entry, error) {
	out := map[string]entry{}
	if c == nil {
		return out, nil
	}
	t, err := c.Tree()
	if err != nil {
		return nil, err
	}
	err = t.Files().ForEach(func(f *object.File) error {
		out[f.Name] = entry{hash: f.Hash, mode: f.Mode}
		return nil
	})
	return out, err
}

func (s *session) blob(h plumbing.Hash) ([]byte, error) {
	b, err := s.r.BlobObject(h)
	if err != nil {
		return nil, err
	}
	rd, err := b.Reader()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rd.Close() }()
	return io.ReadAll(rd)
}

func (s *session) files(es map[string]entry) (ports.FileTree, error) {
	out := make(ports.FileTree, len(es))
	for path, e := range es {
		b, err := s.blob(e.hash)
		if err != nil {
			return nil, err
		}
		out[path] = b
	}
	return out, nil
}

func (s *session) writeBlob(data []byte) (plumbing.Hash, error) {
	obj := s.r.Storer.NewEncodedObject()
	obj.SetType(plumbing.BlobObject)
	w, err := obj.Writer()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if _, err := w.Write(data); err != nil {
		return plumbing.ZeroHash, err
	}
	if err := w.Close(); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.r.Storer.SetEncodedObject(obj)
}

type dir struct {
	files map[string]entry
	dirs  map[string]*dir
}

// writeTree stores the nested trees for a flat path → entry map and returns the root.
func (s *session) writeTree(es map[string]entry) (plumbing.Hash, error) {
	root := &dir{files: map[string]entry{}, dirs: map[string]*dir{}}
	for path, e := range es {
		d := root
		parts := strings.Split(path, "/")
		for _, part := range parts[:len(parts)-1] {
			if d.dirs[part] == nil {
				d.dirs[part] = &dir{files: map[string]entry{}, dirs: map[string]*dir{}}
			}
			d = d.dirs[part]
		}
		d.files[parts[len(parts)-1]] = e
	}
	return s.storeDir(root, s.r.Storer)
}

func (s *session) storeDir(d *dir, st storer.EncodedObjectStorer) (plumbing.Hash, error) {
	var t object.Tree
	for name, e := range d.files {
		t.Entries = append(t.Entries, object.TreeEntry{Name: name, Mode: e.mode, Hash: e.hash})
	}
	for name, sub := range d.dirs {
		h, err := s.storeDir(sub, st)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		t.Entries = append(t.Entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: h})
	}
	// git orders entries by name, a directory's name as if it ended in "/".
	key := func(e object.TreeEntry) string {
		if e.Mode == filemode.Dir {
			return e.Name + "/"
		}
		return e.Name
	}
	slices.SortFunc(t.Entries, func(a, b object.TreeEntry) int { return strings.Compare(key(a), key(b)) })
	obj := st.NewEncodedObject()
	if err := t.Encode(obj); err != nil {
		return plumbing.ZeroHash, err
	}
	return st.SetEncodedObject(obj)
}

func (s *session) writeCommit(tree plumbing.Hash, parents []plumbing.Hash, a ports.Author, message string) (plumbing.Hash, error) {
	now := time.Now()
	c := object.Commit{
		Author:       object.Signature{Name: a.Name, Email: a.Email, When: now},
		Committer:    object.Signature{Name: "RCS Studio", Email: "studio@users.noreply." + s.p.host(), When: now},
		Message:      message,
		TreeHash:     tree,
		ParentHashes: parents,
	}
	obj := s.r.Storer.NewEncodedObject()
	if err := c.Encode(obj); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.r.Storer.SetEncodedObject(obj)
}

// ReadTree returns every file of branch and its head commit.
func (p *Provider) ReadTree(ctx context.Context, repo ports.Repo, branch string) (ports.FileTree, string, error) {
	_, s, done, err := p.open(ctx, repo)
	if err != nil {
		return nil, "", err
	}
	defer done()
	c, err := s.head(branch)
	if err != nil {
		return nil, "", err
	}
	es, err := treeEntries(c)
	if err != nil {
		return nil, "", err
	}
	files, err := s.files(es)
	return files, c.Hash.String(), err
}

// Commit applies changes on branch, whose head must still be base ("" for a new branch).
func (p *Provider) Commit(ctx context.Context, repo ports.Repo, branch, base string, ch ports.Changes, a ports.Author, message string) (string, error) {
	ctx, s, done, err := p.open(ctx, repo)
	if err != nil {
		return "", err
	}
	defer done()
	head, err := s.head(branch)
	if err != nil && !errors.Is(err, ports.ErrBranchNotFound) {
		return "", err
	}
	current := ""
	if head != nil {
		current = head.Hash.String()
	}
	if current != base {
		return "", fmt.Errorf("%s is at %q, not %q: %w", branch, current, base, ports.ErrBaseMoved)
	}
	es, err := treeEntries(head)
	if err != nil {
		return "", err
	}
	for _, path := range ch.Delete {
		delete(es, path)
	}
	for path, data := range ch.Write {
		h, err := s.writeBlob(data)
		if err != nil {
			return "", err
		}
		mode := filemode.Regular
		if old, ok := es[path]; ok && old.mode == filemode.Executable {
			mode = filemode.Executable
		}
		es[path] = entry{hash: h, mode: mode}
	}
	tree, err := s.writeTree(es)
	if err != nil {
		return "", err
	}
	if head != nil && tree == head.TreeHash {
		return current, nil // nothing changed: no empty commit
	}
	var parents []plumbing.Hash
	if head != nil {
		parents = []plumbing.Hash{head.Hash}
	}
	h, err := s.writeCommit(tree, parents, a, message)
	if err != nil {
		return "", err
	}
	if err := s.push(ctx, branch, h); err != nil {
		return "", err
	}
	return h.String(), nil
}

// CreateBranch creates name at from's head; it does nothing when name exists.
func (p *Provider) CreateBranch(ctx context.Context, repo ports.Repo, name, from string) error {
	ctx, s, done, err := p.open(ctx, repo)
	if err != nil {
		return err
	}
	defer done()
	if _, err := s.head(name); err == nil {
		return nil
	}
	c, err := s.head(from)
	if err != nil {
		return err
	}
	err = s.push(ctx, name, c.Hash)
	if errors.Is(err, ports.ErrBaseMoved) {
		return nil // created meanwhile
	}
	return err
}

// Merge merges from into into: a fast-forward when into has nothing of its
// own, otherwise a per-file three-way merge (see threeWay).
func (p *Provider) Merge(ctx context.Context, repo ports.Repo, from, into string, a ports.Author, message string, allowConflicts bool) (ports.MergeResult, error) {
	ctx, s, done, err := p.open(ctx, repo)
	if err != nil {
		return ports.MergeResult{}, err
	}
	defer done()
	fc, err := s.head(from)
	if err != nil {
		return ports.MergeResult{}, err
	}
	ic, err := s.head(into)
	if err != nil {
		return ports.MergeResult{}, err
	}
	if fc.Hash == ic.Hash {
		return ports.MergeResult{SHA: ic.Hash.String()}, nil
	}
	if contained, err := fc.IsAncestor(ic); err != nil {
		return ports.MergeResult{}, err
	} else if contained {
		return ports.MergeResult{SHA: ic.Hash.String()}, nil
	}
	if ff, err := ic.IsAncestor(fc); err != nil {
		return ports.MergeResult{}, err
	} else if ff {
		if err := s.push(ctx, into, fc.Hash); err != nil {
			return ports.MergeResult{}, err
		}
		return ports.MergeResult{SHA: fc.Hash.String()}, nil
	}

	var base *object.Commit
	bases, err := fc.MergeBase(ic)
	if err != nil {
		return ports.MergeResult{}, err
	}
	if len(bases) > 0 {
		base = bases[0]
	}
	trees := make([]map[string]entry, 3)
	for i, c := range []*object.Commit{base, ic, fc} {
		if trees[i], err = treeEntries(c); err != nil {
			return ports.MergeResult{}, err
		}
	}
	files := make([]ports.FileTree, 3)
	for i := range trees {
		if files[i], err = s.files(trees[i]); err != nil {
			return ports.MergeResult{}, err
		}
	}
	merged, conflicts := threeWay(files[0], files[1], files[2], into, from)
	res := ports.MergeResult{Conflicts: conflicts}
	if len(conflicts) > 0 && !allowConflicts {
		return res, fmt.Errorf("merging %s into %s: %d file(s): %w", from, into, len(conflicts), ports.ErrMergeConflict)
	}
	es := make(map[string]entry, len(merged))
	for path, data := range merged {
		// Keep the side's blob and mode when the content is one side's.
		if e, ok := trees[1][path]; ok && bytes.Equal(files[1][path], data) {
			es[path] = e
			continue
		}
		if e, ok := trees[2][path]; ok && bytes.Equal(files[2][path], data) {
			es[path] = e
			continue
		}
		h, err := s.writeBlob(data)
		if err != nil {
			return ports.MergeResult{}, err
		}
		es[path] = entry{hash: h, mode: filemode.Regular}
	}
	tree, err := s.writeTree(es)
	if err != nil {
		return ports.MergeResult{}, err
	}
	h, err := s.writeCommit(tree, []plumbing.Hash{ic.Hash, fc.Hash}, a, message)
	if err != nil {
		return ports.MergeResult{}, err
	}
	if err := s.push(ctx, into, h); err != nil {
		return ports.MergeResult{}, err
	}
	res.SHA = h.String()
	return res, nil
}
