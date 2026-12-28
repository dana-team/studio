package gitlab

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dana-team/studio/internal/ports"
)

// fakeGitLab keeps groups and projects by full path.
type fakeGitLab struct {
	mu       sync.Mutex
	groups   map[string]int
	projects map[string]bool
	posts    []string
	nextID   int
	// ids and marked hold each project's id and deletion mark; gone holds
	// the ids GitLab has removed. deletes lists DELETE calls by id.
	ids     map[string]int
	marked  map[string]bool
	deletes []string
}

// byID is the full path of the project with that id.
func (f *fakeGitLab) byID(id string) (string, bool) {
	for full, n := range f.ids {
		if strconv.Itoa(n) == id && f.projects[full] {
			return full, true
		}
	}
	return "", false
}

func (f *fakeGitLab) writeProject(w http.ResponseWriter, full string) {
	if f.ids[full] == 0 {
		f.nextID++
		f.ids[full] = f.nextID
	}
	marked := ""
	if f.marked[full] {
		marked = "2026-12-27"
	}
	_, _ = fmt.Fprintf(w, `{"id":%d,"http_url_to_repo":"https://gitlab/%s.git","web_url":"https://gitlab/%s","marked_for_deletion_on":%q}`,
		f.ids[full], full, full, marked)
}

func newFakeGitLab(t *testing.T, groups ...string) (*fakeGitLab, *Provider) {
	f := &fakeGitLab{groups: map[string]int{}, projects: map[string]bool{}, nextID: 100, ids: map[string]int{}, marked: map[string]bool{}}
	for _, g := range groups {
		f.nextID++
		f.groups[g] = f.nextID
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, New(Options{URL: srv.URL}, "tok", srv.Client())
}

func (f *fakeGitLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("PRIVATE-TOKEN") != "tok" {
		w.WriteHeader(401)
		return
	}
	path := r.URL.EscapedPath()
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch {
	case r.Method == "GET" && strings.HasPrefix(path, "/api/v4/groups/"):
		full := unescape(strings.TrimPrefix(path, "/api/v4/groups/"))
		if id, ok := f.groups[full]; ok {
			_, _ = fmt.Fprintf(w, `{"id":%d,"full_path":%q}`, id, full)
			return
		}
		w.WriteHeader(404)
	case r.Method == "POST" && path == "/api/v4/groups":
		parent := ""
		if pid, ok := body["parent_id"].(float64); ok {
			for p, id := range f.groups {
				if id == int(pid) {
					parent = p + "/"
				}
			}
		}
		name, _ := body["path"].(string)
		full := parent + name
		f.nextID++
		f.groups[full] = f.nextID
		f.posts = append(f.posts, "group "+full)
		_, _ = fmt.Fprintf(w, `{"id":%d,"full_path":%q}`, f.nextID, full)
	case r.Method == "GET" && path == "/api/v4/users":
		if r.URL.Query().Get("username") == "alice" {
			_, _ = io.WriteString(w, `[{"id":7,"username":"alice","name":"Alice A"}]`)
			return
		}
		_, _ = io.WriteString(w, `[]`)
	case r.Method == "GET" && strings.HasPrefix(path, "/api/v4/projects/"):
		full := unescape(strings.TrimPrefix(path, "/api/v4/projects/"))
		if byID, ok := f.byID(full); ok {
			full = byID
		}
		if f.projects[full] {
			f.writeProject(w, full)
			return
		}
		w.WriteHeader(404)
	case r.Method == "DELETE" && strings.HasPrefix(path, "/api/v4/projects/"):
		id := strings.TrimPrefix(path, "/api/v4/projects/")
		f.deletes = append(f.deletes, id)
		full, ok := f.byID(id)
		if !ok {
			w.WriteHeader(404)
			return
		}
		f.marked[full] = true
		w.WriteHeader(202)
		_, _ = io.WriteString(w, `{"message":"202 Accepted"}`)
	case r.Method == "POST" && path == "/api/v4/projects":
		var parent string
		nsID, _ := body["namespace_id"].(float64)
		for p, id := range f.groups {
			if float64(id) == nsID {
				parent = p
			}
		}
		name, _ := body["path"].(string)
		full := parent + "/" + name
		if body["visibility"] != "private" {
			w.WriteHeader(400)
			return
		}
		f.projects[full] = true
		f.posts = append(f.posts, "project "+full)
		f.writeProject(w, full)
	default:
		w.WriteHeader(404)
	}
}

func unescape(s string) string { return strings.ReplaceAll(s, "%2F", "/") }

func TestEnsureRepo_CreatesNestedGroupsAndProject(t *testing.T) {
	f, p := newFakeGitLab(t, "rcs-apps")
	repo, created, err := p.EnsureRepo(ctx, ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "app"})
	if err != nil || !created {
		t.Fatalf("got %v %v", created, err)
	}
	want := []string{"group rcs-apps/c1", "group rcs-apps/c1/ns1", "project rcs-apps/c1/ns1/app"}
	if strings.Join(f.posts, ",") != strings.Join(want, ",") {
		t.Fatalf("posts %v", f.posts)
	}
	if repo.CloneURL != "https://gitlab/rcs-apps/c1/ns1/app.git" || repo.WebURL != "https://gitlab/rcs-apps/c1/ns1/app" || repo.Ref.App != "app" {
		t.Fatalf("repo %+v", repo)
	}
}

func TestEnsureRepo_ExistingIsIdempotent(t *testing.T) {
	f, p := newFakeGitLab(t, "rcs-apps", "rcs-apps/c1", "rcs-apps/c1/ns1")
	f.projects["rcs-apps/c1/ns1/app"] = true
	_, created, err := p.EnsureRepo(ctx, ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "app"})
	if err != nil || created || len(f.posts) != 0 {
		t.Fatalf("created %v err %v posts %v", created, err, f.posts)
	}
}

func TestAuthorFor_PrivateCommitEmail(t *testing.T) {
	_, p := newFakeGitLab(t, "rcs-apps")
	host := p.host()
	a, err := p.AuthorFor(ctx, "alice")
	if err != nil || a.Name != "Alice A" || a.Email != "7-alice@users.noreply."+host || a.Username != "alice" {
		t.Fatalf("got %+v %v", a, err)
	}
	a, err = p.AuthorFor(ctx, "zed")
	if err != nil || a.Name != "zed" || a.Email != "zed@users.noreply."+host {
		t.Fatalf("unknown user: %+v %v", a, err)
	}
}

func TestDeleteRepo_MarksOnceThenGoneByID(t *testing.T) {
	f, p := newFakeGitLab(t, "rcs-apps", "rcs-apps/c1", "rcs-apps/c1/ns1")
	ref := ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "app"}
	repo, _, err := p.EnsureRepo(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	d, err := p.DeleteRepo(ctx, repo)
	id := strconv.Itoa(f.ids["rcs-apps/c1/ns1/app"])
	if err != nil || d.ID != id || !f.marked["rcs-apps/c1/ns1/app"] {
		t.Fatalf("delete: %+v %v", d, err)
	}
	// Deleting again finds the mark and sends no second DELETE.
	if d2, err := p.DeleteRepo(ctx, repo); err != nil || d2.ID != id || len(f.deletes) != 1 {
		t.Fatalf("again: %+v %v deletes %v", d2, err, f.deletes)
	}
	if gone, err := p.RepoGone(ctx, d); err != nil || gone {
		t.Fatalf("still marked: %v %v", gone, err)
	}
	// GitLab may rename a marked project: the id still finds it.
	f.mu.Lock()
	delete(f.projects, "rcs-apps/c1/ns1/app")
	f.projects["rcs-apps/c1/ns1/app-deletion_scheduled-"+id] = true
	f.ids["rcs-apps/c1/ns1/app-deletion_scheduled-"+id] = f.ids["rcs-apps/c1/ns1/app"]
	f.mu.Unlock()
	if gone, err := p.RepoGone(ctx, d); err != nil || gone {
		t.Fatalf("renamed: %v %v", gone, err)
	}
	f.mu.Lock()
	f.projects = map[string]bool{}
	f.mu.Unlock()
	if gone, err := p.RepoGone(ctx, d); err != nil || !gone {
		t.Fatalf("removed: %v %v", gone, err)
	}
	if _, err := p.DeleteRepo(ctx, repo); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("missing project: %v", err)
	}
}

// A project marked for deletion outside studio is never adopted.
func TestEnsureRepo_RefusesProjectMarkedForDeletion(t *testing.T) {
	f, p := newFakeGitLab(t, "rcs-apps", "rcs-apps/c1", "rcs-apps/c1/ns1")
	f.projects["rcs-apps/c1/ns1/app"] = true
	f.marked["rcs-apps/c1/ns1/app"] = true
	_, _, err := p.EnsureRepo(ctx, ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "app"})
	if !errors.Is(err, ports.ErrRepoPendingDeletion) || len(f.posts) != 0 {
		t.Fatalf("got %v posts %v", err, f.posts)
	}
}

func TestRepoGone_RejectsNonNumericID(t *testing.T) {
	_, p := newFakeGitLab(t, "rcs-apps")
	if _, err := p.RepoGone(ctx, ports.RepoDeletion{ID: "rcs-apps/c1/ns1/app"}); err == nil {
		t.Fatal("a path was taken as an id")
	}
}

// A project restored after studio marked it is marked again; one still
// marked is left alone; one removed is not found.
func TestMarkRepoAgain(t *testing.T) {
	f, p := newFakeGitLab(t, "rcs-apps", "rcs-apps/c1", "rcs-apps/c1/ns1")
	repo, _, err := p.EnsureRepo(ctx, ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "app"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := p.DeleteRepo(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if repo.ID == "" || repo.ID != d.ID {
		t.Fatalf("EnsureRepo gave id %q, the project's is %q", repo.ID, d.ID)
	}
	if again, err := p.MarkRepoAgain(ctx, d); err != nil || again || len(f.deletes) != 1 {
		t.Fatalf("still marked: %v %v deletes %v", again, err, f.deletes)
	}
	f.mu.Lock()
	delete(f.marked, "rcs-apps/c1/ns1/app") // restored in GitLab
	f.mu.Unlock()
	if again, err := p.MarkRepoAgain(ctx, d); err != nil || !again || len(f.deletes) != 2 || !f.marked["rcs-apps/c1/ns1/app"] {
		t.Fatalf("restored: %v %v deletes %v", again, err, f.deletes)
	}
	f.mu.Lock()
	f.projects = map[string]bool{}
	f.mu.Unlock()
	if _, err := p.MarkRepoAgain(ctx, d); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("removed: %v", err)
	}
	if _, err := p.MarkRepoAgain(ctx, ports.RepoDeletion{ID: "rcs-apps/c1/ns1/app"}); err == nil {
		t.Fatal("a path was taken as an id")
	}
}
