package workspacecapp

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/ports"
)

func agentServer(t *testing.T, h http.HandlerFunc) ports.WorkspaceAgent {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ws-tok" {
			w.WriteHeader(401)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return newAgentClient(srv.URL, "ws-tok", srv.Client())
}

func TestPutTree_ValidGzipTar(t *testing.T) {
	type entry struct {
		name string
		mode int64
		body string
		typ  byte
	}
	var got []entry
	a := agentServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PUT" || r.URL.Path != "/_ws/tree" {
			w.WriteHeader(404)
			return
		}
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		tr := tar.NewReader(zr)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				w.WriteHeader(400)
				return
			}
			b, _ := io.ReadAll(tr)
			got = append(got, entry{h.Name, h.Mode, string(b), h.Typeflag})
		}
		w.WriteHeader(204)
	})
	err := a.PutTree(context.Background(), ports.FileTree{"web/src/App.tsx": []byte("app"), "package.json": []byte("{}"), "a/b/c.txt": nil})
	if err != nil {
		t.Fatal(err)
	}
	want := []entry{{"a/b/c.txt", 0o644, "", tar.TypeReg}, {"package.json", 0o644, "{}", tar.TypeReg}, {"web/src/App.tsx", 0o644, "app", tar.TypeReg}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("entry %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestExec_ReturnsResult(t *testing.T) {
	var cmd string
	a := agentServer(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Command string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		cmd = body.Command
		if cmd == "rm" {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":"command must be one of: install, typecheck"}`)
			return
		}
		_, _ = io.WriteString(w, `{"exitCode":2,"output":"error TS2322","timedOut":false}`)
	})
	res, err := a.Exec(context.Background(), "typecheck")
	if err != nil || cmd != "typecheck" || res.ExitCode != 2 || res.Output != "error TS2322" || res.TimedOut {
		t.Fatalf("res %+v err %v", res, err)
	}
	if _, err := a.Exec(context.Background(), "rm"); err == nil || !strings.Contains(err.Error(), "command must be one of") {
		t.Fatalf("got %v", err)
	}
}

func TestPreviewLink_Absolute(t *testing.T) {
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"path":"/_rcs/preview-login?code=abc"}`)
	}))
	defer srv.Close()
	base = srv.URL
	link, err := newAgentClient(base, "ws-tok", srv.Client()).PreviewLink(context.Background())
	if err != nil || link != base+"/_rcs/preview-login?code=abc" {
		t.Fatalf("link %q err %v", link, err)
	}
}

func TestLogs_Lines(t *testing.T) {
	a := agentServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: vite ready\n\ndata: GET /api/notes 200\n\n")
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var lines []string
	err := a.Logs(ctx, func(l string) {
		lines = append(lines, l)
		if len(lines) == 2 {
			cancel()
		}
	})
	if err != nil || strings.Join(lines, "|") != "vite ready|GET /api/notes 200" {
		t.Fatalf("lines %v err %v", lines, err)
	}
}

func TestFiles_RoundTrip(t *testing.T) {
	files := map[string]string{}
	a := agentServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_ws/files":
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []string{"a b/c.ts"}})
		case strings.HasPrefix(r.URL.EscapedPath(), "/_ws/files/"):
			p := strings.TrimPrefix(r.URL.Path, "/_ws/files/")
			switch r.Method {
			case "PUT":
				b, _ := io.ReadAll(r.Body)
				files[p] = string(b)
				w.WriteHeader(204)
			case "GET":
				if v, ok := files[p]; ok {
					_, _ = io.WriteString(w, v)
					return
				}
				w.WriteHeader(404)
			case "DELETE":
				delete(files, p)
				w.WriteHeader(404)
			}
		case r.URL.Path == "/_ws/restart":
			w.WriteHeader(204)
		}
	})
	c := context.Background()
	if err := a.PutFile(c, "a b/c#1.ts", []byte("x")); err != nil || files["a b/c#1.ts"] != "x" {
		t.Fatalf("put %v %v", err, files)
	}
	if b, err := a.GetFile(c, "a b/c#1.ts"); err != nil || string(b) != "x" {
		t.Fatalf("get %q %v", b, err)
	}
	if _, err := a.GetFile(c, "nope"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("missing %v", err)
	}
	if err := a.DeleteFile(c, "nope"); err != nil {
		t.Fatalf("delete missing %v", err)
	}
	if l, err := a.ListFiles(c); err != nil || len(l) != 1 || l[0] != "a b/c.ts" {
		t.Fatalf("list %v %v", l, err)
	}
	if err := a.Restart(c); err != nil {
		t.Fatal(err)
	}
}

// The workspace runs generated code, so studio does not trust the size of
// what its agent answers: an answer over the cap is an error, not memory.
func TestAgentAnswers_AreCapped(t *testing.T) {
	old := maxAnswerBytes
	maxAnswerBytes = 1024
	t.Cleanup(func() { maxAnswerBytes = old })
	a := agentServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ws/files/big.txt":
			w.Write([]byte(strings.Repeat("x", 2048)))
		case "/_ws/files/small.txt":
			w.Write([]byte(strings.Repeat("x", 1024)))
		case "/_ws/files":
			w.Write([]byte(`{"files":["` + strings.Repeat("a", 2048) + `"]}`))
		}
	})
	if _, err := a.GetFile(context.Background(), "big.txt"); err == nil || !strings.Contains(err.Error(), "over") {
		t.Fatalf("big file: %v", err)
	}
	if b, err := a.GetFile(context.Background(), "small.txt"); err != nil || len(b) != 1024 {
		t.Fatalf("file at the cap: %d %v", len(b), err)
	}
	if _, err := a.ListFiles(context.Background()); err == nil {
		t.Fatal("big listing: no error")
	}
}
