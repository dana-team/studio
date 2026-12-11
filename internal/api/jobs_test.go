package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/jobs"
)

type fakeRunner struct {
	mu      sync.Mutex
	runs    []string
	release chan struct{}
	started chan struct{}
}

func (f *fakeRunner) Run(ctx context.Context, name string) (jobs.Report, error) {
	f.mu.Lock()
	f.runs = append(f.runs, name)
	release, started := f.release, f.started
	f.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if release != nil {
		<-release
	}
	return jobs.Report{Job: name, Done: 2, Errors: []string{}}, nil
}

func postJob(h http.Handler, name, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/internal/jobs/"+name, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestJobsEndpoint(t *testing.T) {
	srv, _ := testServer(t)
	r := &fakeRunner{}
	RegisterJobs(srv, "jobs-secret", r)

	if w := postJob(srv, jobs.AccessSync, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", w.Code)
	}
	if w := postJob(srv, jobs.AccessSync, "jobs-secreT"); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", w.Code)
	}
	for _, tok := range []string{"jobs", "jobs-secret-and-more"} {
		if w := postJob(srv, jobs.AccessSync, tok); w.Code != http.StatusUnauthorized {
			t.Fatalf("token %q of another length: %d", tok, w.Code)
		}
	}
	if w := postJob(srv, "nope", "jobs-secret"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown job: %d", w.Code)
	}
	if len(r.runs) != 0 {
		t.Fatalf("ran %v", r.runs)
	}

	w := postJob(srv, jobs.WorkspaceCleanup, "jobs-secret")
	var rep jobs.Report
	if err := json.Unmarshal(w.Body.Bytes(), &rep); w.Code != http.StatusOK || err != nil || rep.Job != jobs.WorkspaceCleanup || rep.Done != 2 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}

	// The same job twice at once: the second is refused; another job runs.
	r.mu.Lock()
	r.release, r.started = make(chan struct{}), make(chan struct{}, 2)
	r.mu.Unlock()
	first := make(chan int)
	go func() { first <- postJob(srv, jobs.PublishTracking, "jobs-secret").Code }()
	<-r.started
	if w := postJob(srv, jobs.PublishTracking, "jobs-secret"); w.Code != http.StatusConflict {
		t.Fatalf("concurrent run: %d", w.Code)
	}
	other := make(chan int)
	go func() { other <- postJob(srv, jobs.AccessSync, "jobs-secret").Code }()
	<-r.started
	close(r.release)
	if c := <-first; c != http.StatusOK {
		t.Fatalf("first run: %d", c)
	}
	if c := <-other; c != http.StatusOK {
		t.Fatalf("other job: %d", c)
	}

	// The jobs token is not a capp-backend token.
	if code, _ := call(srv, http.MethodGet, "/api/v1/me", "jobs-secret"); code != http.StatusUnauthorized {
		t.Fatalf("jobs token on /api/v1/me: %d", code)
	}
}

func TestJobsEndpoint_AbsentWithoutToken(t *testing.T) {
	srv, _ := testServer(t)
	r := &fakeRunner{}
	RegisterJobs(srv, "", r)
	if w := postJob(srv, jobs.AccessSync, ""); w.Code != http.StatusNotFound {
		t.Fatalf("got %d", w.Code)
	}
	if w := postJob(srv, jobs.AccessSync, "anything"); w.Code != http.StatusNotFound || len(r.runs) != 0 {
		t.Fatalf("got %d, runs %v", w.Code, r.runs)
	}
}

func TestJobsEndpoint_RunIsCapped(t *testing.T) {
	if jobRunLimit != 4*time.Minute {
		t.Fatalf("limit %s", jobRunLimit)
	}
}
