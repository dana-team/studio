package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/adapters/store/sqlite"
	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/ports/portstest"
	"github.com/dana-team/studio/internal/prereq"
	"github.com/dana-team/studio/internal/session"
)

type sessionEnv struct {
	backend *fakeBackend
	clock   *testClock
	srv     *Server
	svc     *session.Service
	store   ports.Store
	model   *portstest.Model
	builder *portstest.Builder
	git     *portstest.Git
	preview *portstest.Preview
}

// lastBuildRevision is the revision of the last build started.
func (se *sessionEnv) lastBuildRevision() string {
	return se.builder.Specs[len(se.builder.Specs)-1].Revision
}

// okPrereqs reports every prerequisite ok.
type okPrereqs struct{}

func (okPrereqs) Check(context.Context, ports.Caller, string, string) ([]prereq.Item, error) {
	return []prereq.Item{{ID: "registry-secret", Status: prereq.OK}, {ID: "git-secret", Status: prereq.OK}, {ID: "cfunc-pool", Status: prereq.OK}}, nil
}

func newSessionEnv(t *testing.T) *sessionEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := newFakeBackend(t)
	st, err := sqlite.Open(sqlite.Options{Path: filepath.Join(t.TempDir(), "s.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg := &config.Config{Clusters: []config.Cluster{{Name: "c1", AppHostname: "{app}.apps.example.com", WorkspaceHostname: "ws-{app}.apps.example.com"}}}
	model, builder := &portstest.Model{}, &portstest.Builder{}
	git, preview := portstest.NewGit(), portstest.NewPreview()
	svc := session.New(session.Deps{Config: cfg, Store: st, Git: git, Access: &portstest.AccessSync{}, Template: portstest.Template{},
		Preview: preview, Model: model, Builder: builder, Runtime: &portstest.Runtime{}, Credentials: portstest.Credentials{}, Prereqs: okPrereqs{}})
	t.Cleanup(svc.Close)
	clock := &testClock{t: time.Now()}
	srv := NewServer(Deps{Config: cfg, Backend: cappbackend.New(f.srv.URL, f.srv.Client()), Store: st, Now: clock.now})
	RegisterApps(srv, svc)
	RegisterSessions(srv, svc)
	RegisterPublish(srv, svc)
	return &sessionEnv{backend: f, clock: clock, srv: srv, svc: svc, store: st, model: model, builder: builder, git: git, preview: preview}
}

// testClock is the API's clock; advancing it expires the access caches.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func doJSON(e http.Handler, method, path, token, body string) (int, map[string]any) {
	// A stream that should have been refused ends after the timeout with 200.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// startSession creates app shop as alice and starts her session.
func (se *sessionEnv) startSession(t *testing.T) string {
	t.Helper()
	code, body := doJSON(se.srv, "POST", "/api/v1/clusters/c1/namespaces/ns1/apps", "t-alice", `{"name":"shop"}`)
	if code != 201 {
		t.Fatalf("create app %d %v", code, body)
	}
	code, body = doJSON(se.srv, "POST", "/api/v1/clusters/c1/namespaces/ns1/apps/shop/sessions", "t-alice", "")
	if code != 201 {
		t.Fatalf("start session %d %v", code, body)
	}
	if _, leaked := body["workspaceToken"]; leaked {
		t.Fatal("workspace token in the response")
	}
	return as[string](body["id"])
}

func TestAppRoutes(t *testing.T) {
	se := newSessionEnv(t)
	se.startSession(t)
	code, body := doJSON(se.srv, "GET", "/api/v1/clusters/c1/namespaces/ns1/apps", "t-alice", "")
	if items, _ := body["items"].([]any); code != 200 || len(items) != 1 {
		t.Fatalf("list %d %v", code, body)
	}
	if code, body := doJSON(se.srv, "GET", "/api/v1/clusters/c1/namespaces/ns1/apps/shop", "t-alice", ""); code != 200 || body["cloneUrl"] == "" {
		t.Fatalf("get %d %v", code, body)
	}
	// Where the published app is served (final review, I4).
	if _, body := doJSON(se.srv, "GET", "/api/v1/clusters/c1/namespaces/ns1/apps/shop", "t-alice", ""); body["appUrl"] != "https://shop.apps.example.com" {
		t.Fatalf("appUrl %v", body["appUrl"])
	}
	if _, body := doJSON(se.srv, "GET", "/api/v1/clusters/c1/namespaces/ns1/apps", "t-alice", ""); as[map[string]any](first(body["items"]))["appUrl"] != "https://shop.apps.example.com" {
		t.Fatalf("list appUrl %v", body)
	}
	if code, _ := doJSON(se.srv, "GET", "/api/v1/clusters/c1/namespaces/ns1/apps/nope", "t-alice", ""); code != 404 {
		t.Fatalf("missing app %d", code)
	}
	if code, body := doJSON(se.srv, "POST", "/api/v1/clusters/c1/namespaces/ns1/apps", "t-alice", `{"name":"Bad"}`); code != 400 || errCode(body) != "INVALID_NAME" {
		t.Fatalf("bad name %d %v", code, body)
	}
	if code, _ := doJSON(se.srv, "POST", "/api/v1/clusters/c1/namespaces/ns1/apps", "t-alice", `{"name":"shop"}`); code != 409 {
		t.Fatalf("duplicate %d", code)
	}
	// Another user: the app is locked by alice.
	code, body = doJSON(se.srv, "POST", "/api/v1/clusters/c1/namespaces/ns1/apps/shop/sessions", "t-bob", "")
	if e, _ := body["error"].(map[string]any); code != 409 || e["owner"] != "alice" {
		t.Fatalf("locked %d %v", code, body)
	}
	// Reattach.
	if code, _ := doJSON(se.srv, "POST", "/api/v1/clusters/c1/namespaces/ns1/apps/shop/sessions", "t-alice", ""); code != 200 {
		t.Fatalf("reattach %d", code)
	}
	// Namespace access is still enforced.
	if code, _ := doJSON(se.srv, "GET", "/api/v1/clusters/c1/namespaces/secret-ns/apps", "t-alice", ""); code != 403 {
		t.Fatalf("secret-ns %d", code)
	}
}

// A client that gives up on a session start cancels it, whether or not it
// sent a body: net/http sees the disconnect only once the body is read.
func TestStartSession_ClientDisconnectCancels(t *testing.T) {
	for name, body := range map[string]string{"no body": "", "json body": "{}"} {
		t.Run(name, func(t *testing.T) {
			se := newSessionEnv(t)
			if code, b := doJSON(se.srv, "POST", "/api/v1/clusters/c1/namespaces/ns1/apps", "t-alice", `{"name":"shop"}`); code != 201 {
				t.Fatalf("create app %d %v", code, b)
			}
			entered, cancelled := make(chan struct{}), make(chan bool, 1)
			se.preview.EnsureWait = func(ctx context.Context) error {
				close(entered)
				select {
				case <-ctx.Done():
				case <-time.After(3 * time.Second):
				}
				cancelled <- ctx.Err() != nil
				return ctx.Err()
			}
			hs := httptest.NewServer(se.srv)
			defer hs.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, "POST", hs.URL+"/api/v1/clusters/c1/namespaces/ns1/apps/shop/sessions", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer t-alice")
			go func() {
				if res, err := hs.Client().Do(req); err == nil {
					_ = res.Body.Close()
				}
			}()
			<-entered
			cancel()
			if !<-cancelled {
				t.Fatal("the start went on after the client disconnected")
			}
		})
	}
}

func TestSessionRoutes_OtherUser404(t *testing.T) {
	se := newSessionEnv(t)
	id := se.startSession(t)
	routes := []struct{ method, path, body string }{
		{"GET", "", ""},
		{"POST", "/messages", `{"text":"hi"}`},
		{"POST", "/cancel", ""},
		{"POST", "/heartbeat", ""},
		{"GET", "/events", ""},
		{"GET", "/files", ""},
		{"GET", "/files/rcs-app.yaml", ""},
		{"POST", "/preview-link", ""},
		{"DELETE", "", ""},
	}
	for _, r := range routes {
		if code, body := doJSON(se.srv, r.method, "/api/v1/sessions/"+id+r.path, "t-bob", r.body); code != 404 {
			t.Errorf("bob %s %s: %d %v", r.method, r.path, code, body)
		}
	}
	// The owner gets through (DELETE last).
	for _, r := range routes {
		if r.path == "/events" {
			continue
		}
		if code, body := doJSON(se.srv, r.method, "/api/v1/sessions/"+id+r.path, "t-alice", r.body); code >= 300 {
			t.Errorf("alice %s %s: %d %v", r.method, r.path, code, body)
		}
	}
}

func TestSessionRoutes_MessagesAndFiles(t *testing.T) {
	se := newSessionEnv(t)
	id := se.startSession(t)
	se.model.Add(portstest.Write("web/P.tsx", "p"), portstest.Finish("Added P."))
	code, body := doJSON(se.srv, "POST", "/api/v1/sessions/"+id+"/messages", "t-alice", `{"text":"add P"}`)
	if code != 202 || body["round"] != float64(1) {
		t.Fatalf("message %d %v", code, body)
	}
	if code, body := doJSON(se.srv, "POST", "/api/v1/sessions/"+id+"/messages", "t-alice", `{"text":" "}`); code != 400 {
		t.Fatalf("empty message %d %v", code, body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, body = doJSON(se.srv, "GET", "/api/v1/sessions/"+id, "t-alice", "")
		rounds, _ := body["rounds"].([]any)
		if len(rounds) == 1 && as[map[string]any](rounds[0])["status"] == "committed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("round not committed: %v", body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	req := httptest.NewRequest("GET", "/api/v1/sessions/"+id+"/files/web/P.tsx", nil)
	req.Header.Set("Authorization", "Bearer t-alice")
	w := httptest.NewRecorder()
	se.srv.ServeHTTP(w, req)
	if w.Code != 200 || w.Body.String() != "p" {
		t.Fatalf("file %d %q", w.Code, w.Body.String())
	}
}

// readEvents reads SSE events from a live server until n arrive.
func readEvents(t *testing.T, url, lastID string, n int) []eventJSON {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	req.Header.Set("Authorization", "Bearer t-alice")
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var out []eventJSON
	var id string
	sc := bufio.NewScanner(resp.Body)
	for len(out) < n && sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "data: "):
			var ev eventJSON
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
				t.Fatal(err)
			}
			if ev.Seq > 0 && id != strconvI(ev.Seq) {
				t.Fatalf("id line %q for seq %d", id, ev.Seq)
			}
			out = append(out, ev)
		}
	}
	return out
}

func strconvI(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestEvents_ResumeFromLastEventID(t *testing.T) {
	se := newSessionEnv(t)
	id := se.startSession(t)
	ts := httptest.NewServer(se.srv)
	defer ts.Close()
	all, err := se.store.EventsAfter(context.Background(), id, 0)
	if err != nil || len(all) == 0 {
		t.Fatal(all, err)
	}
	if _, err := se.store.AppendEvent(context.Background(), id, "x.one", map[string]int{"n": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := se.store.AppendEvent(context.Background(), id, "x.two", map[string]int{"n": 2}); err != nil {
		t.Fatal(err)
	}
	last := all[len(all)-1].Seq
	got := readEvents(t, ts.URL+"/api/v1/sessions/"+id+"/events", strconvI(last), 2)
	if len(got) != 2 || got[0].Type != "x.one" || got[1].Type != "x.two" || got[0].Seq != last+1 {
		t.Fatalf("got %+v", got)
	}
	// ?after= works the same.
	got = readEvents(t, ts.URL+"/api/v1/sessions/"+id+"/events?after="+strconvI(last+1), "", 1)
	if got[0].Type != "x.two" {
		t.Fatalf("after: %+v", got)
	}
}

func TestEvents_LiveAfterReplay(t *testing.T) {
	se := newSessionEnv(t)
	id := se.startSession(t)
	ts := httptest.NewServer(se.srv)
	defer ts.Close()
	all, _ := se.store.EventsAfter(context.Background(), id, 0)
	se.model.Add(portstest.Finish("Nothing to change."))
	go func() {
		time.Sleep(100 * time.Millisecond)
		doJSON(se.srv, "POST", "/api/v1/sessions/"+id+"/messages", "t-alice", `{"text":"hi"}`)
	}()
	got := readEvents(t, ts.URL+"/api/v1/sessions/"+id+"/events", "", len(all)+2)
	if got[len(all)].Type != "round.started" {
		t.Fatalf("live events %+v", got[len(all):])
	}
	se.svc.Close()
}

// A user who lost access to the namespace cannot use their old session.
func TestSessionRoutes_LostNamespaceAccess403(t *testing.T) {
	se := newSessionEnv(t)
	id := se.startSession(t)
	se.backend.revoked.Store("t-alice", true)
	se.clock.advance(time.Minute)
	for _, p := range []string{"", "/files", "/files/rcs-app.yaml", "/events"} {
		if code, body := doJSON(se.srv, "GET", "/api/v1/sessions/"+id+p, "t-alice", ""); code != 403 {
			t.Errorf("GET %s after losing access: %d %v", p, code, body)
		}
	}
	if code, body := doJSON(se.srv, "POST", "/api/v1/sessions/"+id+"/messages", "t-alice", `{"text":"hi"}`); code != 403 {
		t.Errorf("message after losing access: %d %v", code, body)
	}
}

// An ended session no longer reads the live draft.
func TestSessionRoutes_EndedSessionFiles409(t *testing.T) {
	se := newSessionEnv(t)
	id := se.startSession(t)
	if code, _ := doJSON(se.srv, "DELETE", "/api/v1/sessions/"+id, "t-alice", ""); code != 204 {
		t.Fatalf("end %d", code)
	}
	for _, p := range []string{"/files", "/files/rcs-app.yaml"} {
		if code, body := doJSON(se.srv, "GET", "/api/v1/sessions/"+id+p, "t-alice", ""); code != 409 || errCode(body) != "SESSION_NOT_ACTIVE" {
			t.Errorf("GET %s of an ended session: %d %v", p, code, body)
		}
	}
}

// Reading a namespace is not enough to make studio write: creating an app,
// starting a session and publishing need edit rights (spec anti-goal: studio
// never has more rights than the user).
func TestMutatingRoutes_ViewerForbidden(t *testing.T) {
	se := newSessionEnv(t)
	se.startSession(t)
	base := "/api/v1/clusters/c1/namespaces/ns1/apps"
	if code, body := doJSON(se.srv, "GET", base, "t-viewer", ""); code != 200 {
		t.Fatalf("viewer list %d %v", code, body)
	}
	for _, r := range []struct{ path, body string }{
		{base, `{"name":"other"}`},
		{base + "/shop/sessions", ""},
		{base + "/shop/publish", ""},
		{base + "/shop/sync", ""},
	} {
		if code, body := doJSON(se.srv, "POST", r.path, "t-viewer", r.body); code != 403 || errCode(body) != "EDIT_FORBIDDEN" {
			t.Errorf("viewer POST %s: %d %v", r.path, code, body)
		}
	}
	if code, body := doJSON(se.srv, "DELETE", base+"/shop", "t-viewer", ""); code != 403 || errCode(body) != "EDIT_FORBIDDEN" {
		t.Errorf("viewer DELETE: %d %v", code, body)
	}
	if apps, _ := se.store.ListApps(context.Background(), "c1", "ns1"); len(apps) != 1 || apps[0].Deletion != nil {
		t.Fatalf("viewer created or deleted an app: %v", apps)
	}
}

// Shutdown closes event streams without cancelling other requests.
func TestEvents_CloseStreamsEndsStream(t *testing.T) {
	se := newSessionEnv(t)
	id := se.startSession(t)
	ts := httptest.NewServer(se.srv)
	defer ts.Close()
	req, _ := http.NewRequest("GET", ts.URL+"/api/v1/sessions/"+id+"/events", nil)
	req.Header.Set("Authorization", "Bearer t-alice")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	done := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, resp.Body); close(done) }()
	se.srv.CloseStreams()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stream still open after CloseStreams")
	}
}

// countingReader serves n bytes of a JSON body and counts what was read.
type countingReader struct {
	n, read int
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.read >= r.n {
		return 0, io.EOF
	}
	k := min(len(p), r.n-r.read)
	for i := range k {
		switch r.read + i {
		case 0:
			p[i] = '{'
		case 1, 6:
			p[i] = '"'
		case 2, 3, 4, 5:
			p[i] = "text"[r.read+i-2]
		case 7:
			p[i] = ':'
		case 8:
			p[i] = '"'
		default:
			p[i] = 'a'
		}
	}
	r.read += k
	return k, nil
}

func TestMessages_BodyLimit(t *testing.T) {
	se := newSessionEnv(t)
	id := se.startSession(t)
	for _, path := range []string{"/api/v1/sessions/" + id + "/messages", "/api/v1/clusters/c1/namespaces/ns1/apps"} {
		body := &countingReader{n: 2 << 20}
		req := httptest.NewRequest(http.MethodPost, path, body)
		req.Header.Set("Authorization", "Bearer t-alice")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		se.srv.ServeHTTP(w, req)
		if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "TOO_LARGE") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if body.read >= body.n {
			t.Fatalf("%s: read the whole %d bytes", path, body.read)
		}
	}
}
