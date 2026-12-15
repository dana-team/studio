package gitlab

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
}

func newFakeGitLab(t *testing.T, groups ...string) (*fakeGitLab, *Provider) {
	f := &fakeGitLab{groups: map[string]int{}, projects: map[string]bool{}, nextID: 100}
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
		if f.projects[full] {
			_, _ = fmt.Fprintf(w, `{"http_url_to_repo":"https://gitlab/%s.git","web_url":"https://gitlab/%s"}`, full, full)
			return
		}
		w.WriteHeader(404)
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
		_, _ = fmt.Fprintf(w, `{"http_url_to_repo":"https://gitlab/%s.git","web_url":"https://gitlab/%s"}`, full, full)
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
