package namespacegitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dana-team/studio/internal/adapters/git/gitlab"
	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/ports"
)

var (
	ctx   = context.Background()
	alice = ports.Caller{Token: "t-alice", Username: "alice"}
	ref   = ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "app"}
)

func backend(t *testing.T, namespaceJSON string) *cappbackend.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/clusters/c1/namespaces/ns1" || r.Header.Get("Authorization") != "Bearer t-alice" {
			w.WriteHeader(404)
			return
		}
		_, _ = io.WriteString(w, namespaceJSON)
	}))
	t.Cleanup(srv.Close)
	return cappbackend.New(srv.URL, srv.Client())
}

// fakeGitLab holds the members of rcs-apps/c1/ns1 and the known users.
type fakeGitLab struct {
	mu      sync.Mutex
	members map[string]int // username -> access level
	users   map[string]int // username -> id
	shares  []string
	calls   []string
}

func (f *fakeGitLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.EscapedPath()
	byID := func(id string) string {
		for u, uid := range f.users {
			if fmt.Sprint(uid) == id {
				return u
			}
		}
		return ""
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	const group = "/api/v4/groups/rcs-apps%2Fc1%2Fns1"
	switch {
	case r.Method == "GET" && path == "/api/v4/users":
		u := r.URL.Query().Get("username")
		if id, ok := f.users[u]; ok {
			_, _ = fmt.Fprintf(w, `[{"id":%d,"username":%q,"name":%q}]`, id, u, strings.ToUpper(u))
			return
		}
		_, _ = io.WriteString(w, `[]`)
	case r.Method == "GET" && path == group+"/members":
		if r.URL.Query().Get("page") != "1" {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		var out []map[string]any
		for u, lvl := range f.members {
			out = append(out, map[string]any{"id": f.users[u], "username": u, "access_level": lvl})
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == "POST" && path == group+"/members":
		u := byID(fmt.Sprint(body["user_id"]))
		level, _ := body["access_level"].(float64)
		f.members[u] = int(level)
		f.calls = append(f.calls, fmt.Sprintf("add %s %d", u, f.members[u]))
	case r.Method == "PUT" && strings.HasPrefix(path, group+"/members/"):
		u := byID(strings.TrimPrefix(path, group+"/members/"))
		level, _ := body["access_level"].(float64)
		f.members[u] = int(level)
		f.calls = append(f.calls, fmt.Sprintf("update %s %d", u, f.members[u]))
	case r.Method == "DELETE" && strings.HasPrefix(path, group+"/members/"):
		u := byID(strings.TrimPrefix(path, group+"/members/"))
		delete(f.members, u)
		f.calls = append(f.calls, "remove "+u)
	case r.Method == "GET" && path == "/api/v4/groups/ldap%2Fteam-a":
		_, _ = io.WriteString(w, `{"id":555,"full_path":"ldap/team-a"}`)
	case r.Method == "POST" && path == group+"/share":
		f.shares = append(f.shares, fmt.Sprintf("%v %v", body["group_id"], body["group_access"]))
	default:
		w.WriteHeader(404)
	}
}

func setup(t *testing.T, opts gitlab.Options, namespaceJSON string, members map[string]int) (*Sync, *fakeGitLab) {
	f := &fakeGitLab{members: members, users: map[string]int{"alice": 1, "bob": 2, "carol": 3, "studio-bot": 9, "dave": 4}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	opts.URL, opts.RootGroup = srv.URL, "rcs-apps"
	g := gitlab.New(opts, "tok", srv.Client())
	return New(backend(t, namespaceJSON), g), f
}

func TestSync_KubernetesModeUsers(t *testing.T) {
	s, f := setup(t, gitlab.Options{KeepMembers: []string{"studio-bot"}},
		`{"name":"ns1","users":["alice","bob"]}`, map[string]int{"alice": 30, "carol": 30, "studio-bot": 50})
	rep, err := s.Sync(ctx, alice, ref)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"alice": 30, "bob": 30, "studio-bot": 50}
	for u, lvl := range want {
		if f.members[u] != lvl {
			t.Fatalf("members %v", f.members)
		}
	}
	if len(f.members) != 3 || !slices.Equal(rep.Added, []string{"bob"}) || !slices.Equal(rep.Removed, []string{"carol"}) {
		t.Fatalf("members %v report %+v", f.members, rep)
	}
}

func TestSync_PolicyBindings(t *testing.T) {
	s, f := setup(t, gitlab.Options{},
		`{"name":"ns1","users":["alice"],"bindings":[{"kind":"User","name":"alice","role":"editor"},{"kind":"User","name":"bob","role":"viewer"},{"kind":"User","name":"bob","role":"editor"},{"kind":"User","name":"carol","role":"viewer"},{"kind":"Group","name":"team-a","role":"editor"}]}`,
		map[string]int{"carol": 30})
	rep, err := s.Sync(ctx, alice, ref)
	if err != nil {
		t.Fatal(err)
	}
	if f.members["alice"] != 30 || f.members["bob"] != 30 || f.members["carol"] != 20 {
		t.Fatalf("members %v", f.members)
	}
	if !slices.Equal(rep.Updated, []string{"carol"}) || !slices.Contains(rep.Skipped, "group:team-a") || len(rep.Warnings) == 0 || len(f.shares) != 0 {
		t.Fatalf("report %+v shares %v", rep, f.shares)
	}
}

func TestSync_GroupShareWithPrefix(t *testing.T) {
	s, f := setup(t, gitlab.Options{GroupSharePrefix: "ldap"},
		`{"name":"ns1","bindings":[{"kind":"Group","name":"team-a","role":"viewer"}]}`, map[string]int{})
	if _, err := s.Sync(ctx, alice, ref); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.shares, []string{"555 20"}) {
		t.Fatalf("shares %v", f.shares)
	}
}

func TestSync_UnknownGitLabUserSkipped(t *testing.T) {
	s, f := setup(t, gitlab.Options{}, `{"name":"ns1","users":["alice","zed"]}`, map[string]int{})
	rep, err := s.Sync(ctx, alice, ref)
	if err != nil || !slices.Equal(rep.Skipped, []string{"zed"}) || f.members["alice"] != 30 {
		t.Fatalf("report %+v err %v members %v", rep, err, f.members)
	}
}

func TestSync_MembershipUnavailableIsWarning(t *testing.T) {
	s, f := setup(t, gitlab.Options{}, `{"name":"ns1"}`, map[string]int{"carol": 30})
	rep, err := s.Sync(ctx, alice, ref)
	if err != nil || len(rep.Warnings) != 1 || len(f.calls) != 0 || f.members["carol"] != 30 {
		t.Fatalf("report %+v err %v calls %v", rep, err, f.calls)
	}
}
