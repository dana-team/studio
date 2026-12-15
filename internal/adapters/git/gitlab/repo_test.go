package gitlab

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	"github.com/go-git/go-git/v5/plumbing/transport/server"

	"github.com/dana-team/studio/internal/ports"
)

func TestMain(m *testing.M) {
	// Serve file:// in process, so the tests need no git binary.
	client.InstallProtocol("file", server.DefaultServer)
	os.Exit(m.Run())
}

var (
	ctx   = context.Background()
	alice = ports.Author{Username: "alice", Name: "alice", Email: "7-alice@users.noreply.gitlab.example.com"}
)

func bareRepo(t *testing.T) (ports.Repo, string) {
	t.Helper()
	dir := t.TempDir()
	if _, err := git.PlainInit(dir, true); err != nil {
		t.Fatal(err)
	}
	return ports.Repo{CloneURL: "file://" + dir}, dir
}

func provider() *Provider {
	return New(Options{URL: "https://gitlab.example.com"}, "SECRET-123", http.DefaultClient)
}

func headCommit(t *testing.T, dir, branch string) *object.Commit {
	t.Helper()
	r, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := r.Reference(plumbing.NewBranchReferenceName(branch), true)
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.CommitObject(ref.Hash())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func commit(t *testing.T, p *Provider, repo ports.Repo, branch, base string, write map[string]string, del ...string) string {
	t.Helper()
	ch := ports.Changes{Write: ports.FileTree{}, Delete: del}
	for k, v := range write {
		ch.Write[k] = []byte(v)
	}
	sha, err := p.Commit(ctx, repo, branch, base, ch, alice, "change")
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func TestCommit_AuthorAndBase(t *testing.T) {
	p := provider()
	repo, dir := bareRepo(t)
	first := commit(t, p, repo, "main", "", map[string]string{"a.txt": "1", "web/src/App.tsx": "x"})
	second := commit(t, p, repo, "main", first, map[string]string{"a.txt": "2"}, "web/src/App.tsx")
	c := headCommit(t, dir, "main")
	if c.Hash.String() != second || c.Author.Email != alice.Email || c.Author.Name != "alice" || !strings.Contains(c.Committer.Name, "Studio") {
		t.Fatalf("commit %v author %v committer %v", c.Hash, c.Author, c.Committer)
	}
	if len(c.ParentHashes) != 1 || c.ParentHashes[0].String() != first {
		t.Fatalf("parents %v", c.ParentHashes)
	}
	tree, head, err := p.ReadTree(ctx, repo, "main")
	if err != nil || head != second || string(tree["a.txt"]) != "2" || len(tree) != 1 {
		t.Fatalf("tree %v head %s err %v", tree, head, err)
	}
	if _, err := p.Commit(ctx, repo, "main", first, ports.Changes{Write: ports.FileTree{"b": []byte("b")}}, alice, "stale"); !errors.Is(err, ports.ErrBaseMoved) {
		t.Fatalf("stale base: %v", err)
	}
	if _, err := p.Commit(ctx, repo, "main", "", ports.Changes{Write: ports.FileTree{"b": []byte("b")}}, alice, "as new"); !errors.Is(err, ports.ErrBaseMoved) {
		t.Fatalf("empty base on an existing branch: %v", err)
	}
}

func TestReadTree_MissingBranch(t *testing.T) {
	p := provider()
	repo, _ := bareRepo(t)
	if _, _, err := p.ReadTree(ctx, repo, "main"); !errors.Is(err, ports.ErrBranchNotFound) {
		t.Fatalf("empty repo: %v", err)
	}
	commit(t, p, repo, "main", "", map[string]string{"a": "1"})
	if _, _, err := p.ReadTree(ctx, repo, "studio/draft"); !errors.Is(err, ports.ErrBranchNotFound) {
		t.Fatalf("missing branch: %v", err)
	}
}

func TestCreateBranch_FromMainAndIdempotent(t *testing.T) {
	p := provider()
	repo, dir := bareRepo(t)
	m := commit(t, p, repo, "main", "", map[string]string{"a": "1"})
	if err := p.CreateBranch(ctx, repo, "studio/draft", "main"); err != nil {
		t.Fatal(err)
	}
	d := commit(t, p, repo, "studio/draft", m, map[string]string{"a": "2"})
	if err := p.CreateBranch(ctx, repo, "studio/draft", "main"); err != nil {
		t.Fatal(err)
	}
	if got := headCommit(t, dir, "studio/draft").Hash.String(); got != d {
		t.Fatalf("existing branch was moved: %s", got)
	}
}

// diverge makes main and studio/draft each gain one commit after a shared one.
func diverge(t *testing.T, p *Provider, repo ports.Repo, base, onMain, onDraft map[string]string) {
	t.Helper()
	b := commit(t, p, repo, "main", "", base)
	if err := p.CreateBranch(ctx, repo, "studio/draft", "main"); err != nil {
		t.Fatal(err)
	}
	if onMain != nil {
		commit(t, p, repo, "main", b, onMain)
	}
	if onDraft != nil {
		commit(t, p, repo, "studio/draft", b, onDraft)
	}
}

func TestMerge_FastForward(t *testing.T) {
	p := provider()
	repo, dir := bareRepo(t)
	diverge(t, p, repo, map[string]string{"a": "1"}, nil, map[string]string{"a": "2"})
	draft := headCommit(t, dir, "studio/draft").Hash.String()
	res, err := p.Merge(ctx, repo, "studio/draft", "main", alice, "publish", false)
	if err != nil || res.SHA != draft || len(res.Conflicts) != 0 {
		t.Fatalf("got %+v %v", res, err)
	}
	if headCommit(t, dir, "main").Hash.String() != draft {
		t.Fatal("main was not fast-forwarded")
	}
	// Merging again changes nothing.
	if res, err := p.Merge(ctx, repo, "studio/draft", "main", alice, "publish", false); err != nil || res.SHA != draft {
		t.Fatalf("again: %+v %v", res, err)
	}
}

func TestMerge_ThreeWayClean(t *testing.T) {
	p := provider()
	repo, dir := bareRepo(t)
	diverge(t, p, repo,
		map[string]string{"a.txt": "a", "b.txt": "b", "gone.txt": "g", "same.txt": "s"},
		map[string]string{"a.txt": "a-main", "same.txt": "s2"},
		map[string]string{"b.txt": "b-draft", "same.txt": "s2"})
	// draft also deletes gone.txt
	_, head, _ := p.ReadTree(ctx, repo, "studio/draft")
	commit(t, p, repo, "studio/draft", head, nil, "gone.txt")
	mainHead := headCommit(t, dir, "main").Hash.String()
	draftHead := headCommit(t, dir, "studio/draft").Hash.String()

	res, err := p.Merge(ctx, repo, "main", "studio/draft", alice, "merge main", false)
	if err != nil || len(res.Conflicts) != 0 {
		t.Fatalf("got %+v %v", res, err)
	}
	c := headCommit(t, dir, "studio/draft")
	if c.Hash.String() != res.SHA || len(c.ParentHashes) != 2 || c.ParentHashes[0].String() != draftHead || c.ParentHashes[1].String() != mainHead {
		t.Fatalf("merge commit %v parents %v", c.Hash, c.ParentHashes)
	}
	tree, _, _ := p.ReadTree(ctx, repo, "studio/draft")
	if string(tree["a.txt"]) != "a-main" || string(tree["b.txt"]) != "b-draft" || string(tree["same.txt"]) != "s2" {
		t.Fatalf("tree %v", tree)
	}
	if _, ok := tree["gone.txt"]; ok {
		t.Fatal("gone.txt came back")
	}
}

func TestMerge_ConflictAllowed(t *testing.T) {
	p := provider()
	repo, _ := bareRepo(t)
	diverge(t, p, repo, map[string]string{"a.txt": "base\n"}, map[string]string{"a.txt": "main version\n"}, map[string]string{"a.txt": "draft version\n"})
	res, err := p.Merge(ctx, repo, "main", "studio/draft", alice, "merge main", true)
	if err != nil || len(res.Conflicts) != 1 || res.Conflicts[0] != "a.txt" {
		t.Fatalf("got %+v %v", res, err)
	}
	tree, head, _ := p.ReadTree(ctx, repo, "studio/draft")
	want := "<<<<<<< studio/draft\ndraft version\n=======\nmain version\n>>>>>>> main\n"
	if head != res.SHA || string(tree["a.txt"]) != want {
		t.Fatalf("a.txt = %q", tree["a.txt"])
	}
}

func TestMerge_ConflictNotAllowed(t *testing.T) {
	p := provider()
	repo, dir := bareRepo(t)
	diverge(t, p, repo, map[string]string{"a.txt": "base"}, map[string]string{"a.txt": "main"}, map[string]string{"a.txt": "draft"})
	before := headCommit(t, dir, "main").Hash
	res, err := p.Merge(ctx, repo, "studio/draft", "main", alice, "publish", false)
	if !errors.Is(err, ports.ErrMergeConflict) || len(res.Conflicts) != 1 {
		t.Fatalf("got %+v %v", res, err)
	}
	if headCommit(t, dir, "main").Hash != before {
		t.Fatal("main moved")
	}
}

func TestMerge_MissingBranch(t *testing.T) {
	p := provider()
	repo, _ := bareRepo(t)
	commit(t, p, repo, "main", "", map[string]string{"a": "1"})
	if _, err := p.Merge(ctx, repo, "studio/draft", "main", alice, "m", false); !errors.Is(err, ports.ErrBranchNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestRepoOps_TokenNeverInErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("denied for SECRET-123 / b2F1dGgyOlNFQ1JFVC0xMjM="))
	}))
	defer srv.Close()
	p := provider()
	_, _, err := p.ReadTree(ctx, ports.Repo{CloneURL: srv.URL + "/g/app.git"}, "main")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "SECRET-123") || strings.Contains(err.Error(), "b2F1dGgyOlNFQ1JFVC0xMjM=") {
		t.Fatalf("token leaked: %v", err)
	}
}

func TestMerge_BinaryConflictTakesInto(t *testing.T) {
	p := provider()
	repo, _ := bareRepo(t)
	diverge(t, p, repo, map[string]string{"logo.png": "base\x00"}, map[string]string{"logo.png": "main\x00"}, map[string]string{"logo.png": "draft\x00"})
	res, err := p.Merge(ctx, repo, "main", "studio/draft", alice, "merge main", true)
	if err != nil || len(res.Conflicts) != 1 || res.Conflicts[0] != "logo.png" {
		t.Fatalf("got %+v %v", res, err)
	}
	tree, _, _ := p.ReadTree(ctx, repo, "studio/draft")
	if string(tree["logo.png"]) != "draft\x00" {
		t.Fatalf("logo.png = %q", tree["logo.png"])
	}
}

func TestMerge_ModifiedAndDeletedConflicts(t *testing.T) {
	p := provider()
	repo, _ := bareRepo(t)
	diverge(t, p, repo, map[string]string{"a.txt": "base\n", "keep": "k"}, map[string]string{"a.txt": "main\n"}, nil)
	_, head, _ := p.ReadTree(ctx, repo, "studio/draft")
	commit(t, p, repo, "studio/draft", head, nil, "a.txt")
	res, err := p.Merge(ctx, repo, "main", "studio/draft", alice, "merge main", true)
	if err != nil || len(res.Conflicts) != 1 {
		t.Fatalf("got %+v %v", res, err)
	}
	tree, _, _ := p.ReadTree(ctx, repo, "studio/draft")
	if string(tree["a.txt"]) != "<<<<<<< studio/draft\n=======\nmain\n>>>>>>> main\n" {
		t.Fatalf("a.txt = %q", tree["a.txt"])
	}
}

func TestRepoOps_MissingRepository(t *testing.T) {
	p := provider()
	_, _, err := p.ReadTree(ctx, ports.Repo{CloneURL: "file://" + t.TempDir() + "/nope.git"}, "main")
	if !errors.Is(err, ErrRepoNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestRepoOps_WaitForAFreeSlot(t *testing.T) {
	p := provider()
	repo, _ := bareRepo(t)
	for range cap(p.slots) {
		p.slots <- struct{}{}
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, _, err := p.ReadTree(short, repo, "main"); !errors.Is(err, ErrBusy) {
		t.Fatalf("got %v", err)
	}
	<-p.slots
	if _, _, err := p.ReadTree(ctx, repo, "main"); !errors.Is(err, ports.ErrBranchNotFound) {
		t.Fatalf("after a slot freed: %v", err)
	}
}

func TestCommit_UnchangedTreeIsNoCommit(t *testing.T) {
	p := provider()
	repo, dir := bareRepo(t)
	first := commit(t, p, repo, "main", "", map[string]string{"a.txt": "1", "b.txt": "2"})
	again := commit(t, p, repo, "main", first, map[string]string{"a.txt": "1"})
	if again != first || headCommit(t, dir, "main").Hash.String() != first {
		t.Fatalf("an unchanged tree made commit %s (head %s), want %s", again, headCommit(t, dir, "main").Hash, first)
	}
	// Deleting a file that does not exist changes nothing either.
	if sha := commit(t, p, repo, "main", first, nil, "missing.txt"); sha != first {
		t.Fatalf("got %s", sha)
	}
}
