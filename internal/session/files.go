package session

import (
	"context"
	"maps"

	"github.com/dana-team/studio/internal/agent"
	"github.com/dana-team/studio/internal/ports"
)

// draftFiles is agent.Files over the session's draft tree and its Store
// overlay: every write is recorded in the Store at once, so it survives a
// failed round and a restart.
type draftFiles struct {
	ctx       context.Context
	store     ports.Store
	sessionID string
	tree      ports.FileTree
}

var _ agent.Files = (*draftFiles)(nil)

func (f *draftFiles) Tree() ports.FileTree { return maps.Clone(f.tree) }

func (f *draftFiles) Write(p string, data []byte) error {
	if err := f.store.PutOverlay(f.ctx, f.sessionID, p, data); err != nil {
		return err
	}
	f.tree[p] = data
	return nil
}

func (f *draftFiles) Delete(p string) error {
	if err := f.store.DeleteOverlay(f.ctx, f.sessionID, p); err != nil {
		return err
	}
	delete(f.tree, p)
	return nil
}

// apply returns base with the overlay's changes.
func apply(base ports.FileTree, ov ports.Changes) ports.FileTree {
	t := maps.Clone(base)
	if t == nil {
		t = ports.FileTree{}
	}
	maps.Copy(t, ov.Write)
	for _, p := range ov.Delete {
		delete(t, p)
	}
	return t
}

// draftTree is the session's draft (cached per head) plus its overlay.
func (s *Service) draftTree(ctx context.Context, sess ports.Session, app ports.App) (ports.FileTree, error) {
	base, err := s.baseTree(ctx, sess, app)
	if err != nil {
		return nil, err
	}
	ov, err := s.d.Store.Overlay(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	return apply(base, ov), nil
}

// baseTree is the draft branch at the session's head. It is read from git
// once per head and cached.
func (s *Service) baseTree(ctx context.Context, sess ports.Session, app ports.App) (ports.FileTree, error) {
	s.mu.Lock()
	c, ok := s.trees[sess.ID]
	s.mu.Unlock()
	if ok && c.head == sess.DraftHead {
		return c.tree, nil
	}
	tree, head, err := s.d.Git.ReadTree(ctx, repoOf(app), ports.BranchDraft)
	if err != nil {
		return nil, err
	}
	s.cacheTree(sess.ID, head, tree)
	return tree, nil
}

func (s *Service) cacheTree(sessionID, head string, tree ports.FileTree) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trees[sessionID] = cachedTree{head: head, tree: tree}
}

type cachedTree struct {
	head string
	tree ports.FileTree
}
