// Package backendtest is an in-memory capp-backend for adapter tests: it
// keeps namespaced resources (capps, secrets, imagebuilds, cfunc functions
// and pools) as JSON objects and records every write.
package backendtest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dana-team/studio/internal/cappbackend"
)

// Request is one recorded write.
type Request struct {
	Method string
	Kind   string
	Name   string
	Body   map[string]any
}

// Backend is the fake. Objects are keyed by namespace, kind and name.
type Backend struct {
	mu      sync.Mutex
	objects map[string]map[string]any
	Writes  []Request
	// Status, when set, is merged into a GET of that kind/name (e.g. "capps/app").
	Status map[string]map[string]any
	// Refuse lists statuses to answer, in order, to writes of an action on
	// an object, keyed "kind/name/action" (e.g. "imagebuilds/app/rebuild").
	Refuse map[string][]int
	srv    *httptest.Server
}

// New starts the fake and returns it with a client for it.
func New(t *testing.T) (*Backend, *cappbackend.Client) {
	b := &Backend{objects: map[string]map[string]any{}, Status: map[string]map[string]any{}, Refuse: map[string][]int{}}
	b.srv = httptest.NewServer(b)
	t.Cleanup(b.srv.Close)
	return b, cappbackend.New(b.srv.URL, b.srv.Client())
}

func key(ns, kind, name string) string { return ns + "|" + kind + "|" + name }

// Get returns a stored object, or nil.
func (b *Backend) Get(ns, kind, name string) map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.objects[key(ns, kind, name)]
}

// Put stores an object directly.
func (b *Backend) Put(ns, kind, name string, obj map[string]any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	obj["name"] = name
	b.objects[key(ns, kind, name)] = obj
}

// WritesOf lists the recorded writes of one kind, as "METHOD name".
func (b *Backend) WritesOf(kind string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, w := range b.Writes {
		if w.Kind == kind {
			out = append(out, w.Method+" "+w.Name)
		}
	}
	return out
}

// Last returns the last write of kind/name, or nil.
func (b *Backend) Last(kind, name string) map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.Writes) - 1; i >= 0; i-- {
		if w := b.Writes[i]; w.Kind == kind && w.Name == name && w.Body != nil {
			return w.Body
		}
	}
	return nil
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": msg}})
}

func (b *Backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// /api/v1/clusters/<c>/namespaces/<ns>/<kind...>[/<name>]
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/clusters/"), "/")
	if len(parts) < 4 || parts[1] != "namespaces" {
		writeErr(w, 404, "NOT_FOUND", "no route")
		return
	}
	ns, rest := parts[2], parts[3:]
	kind, name := rest[0], ""
	if kind == "cfunc" && len(rest) > 1 {
		kind, rest = "cfunc/"+rest[1], rest[1:]
	}
	if len(rest) > 1 {
		name = rest[1]
	}
	action := ""
	if len(rest) > 2 {
		action = rest[2]
	}
	var body map[string]any
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
	}
	k := key(ns, kind, name)
	w.Header().Set("Content-Type", "application/json")
	if action != "" && r.Method == http.MethodPost {
		// An action on an object, such as an ImageBuild's rebuild.
		b.Writes = append(b.Writes, Request{Method: http.MethodPost, Kind: kind, Name: name + "/" + action, Body: body})
		if _, ok := b.objects[k]; !ok {
			writeErr(w, 404, "NOT_FOUND", kind+" "+name+" not found")
			return
		}
		if refuse := b.Refuse[kind+"/"+name+"/"+action]; len(refuse) > 0 {
			b.Refuse[kind+"/"+name+"/"+action] = refuse[1:]
			writeErr(w, refuse[0], "REFUSED", action+" refused")
			return
		}
		w.WriteHeader(202)
		_, _ = io.WriteString(w, `{"accepted":true}`)
		return
	}
	switch r.Method {
	case "GET":
		obj, ok := b.objects[k]
		if !ok {
			writeErr(w, 404, "NOT_FOUND", kind+" "+name+" not found")
			return
		}
		out := map[string]any{}
		for k, v := range obj {
			out[k] = v
		}
		for k, v := range b.Status[kind+"/"+name] {
			out[k] = v
		}
		_ = json.NewEncoder(w).Encode(out)
	case "POST":
		n, _ := body["name"].(string)
		b.Writes = append(b.Writes, Request{Method: "POST", Kind: kind, Name: n, Body: body})
		if _, ok := b.objects[key(ns, kind, n)]; ok {
			writeErr(w, 409, "CONFLICT", kind+" "+n+" already exists")
			return
		}
		b.objects[key(ns, kind, n)] = body
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(body)
	case "PUT":
		b.Writes = append(b.Writes, Request{Method: "PUT", Kind: kind, Name: name, Body: body})
		if _, ok := b.objects[k]; !ok {
			writeErr(w, 404, "NOT_FOUND", kind+" "+name+" not found")
			return
		}
		body["name"] = name
		// Like capp-backend: an update without labels keeps the object's.
		if _, ok := body["labels"]; !ok {
			if l, ok := b.objects[k]["labels"]; ok {
				body["labels"] = l
			}
		}
		b.objects[k] = body
		_ = json.NewEncoder(w).Encode(body)
	case "DELETE":
		b.Writes = append(b.Writes, Request{Method: "DELETE", Kind: kind, Name: name})
		if _, ok := b.objects[k]; !ok {
			writeErr(w, 404, "NOT_FOUND", kind+" "+name+" not found")
			return
		}
		delete(b.objects, k)
		_, _ = io.WriteString(w, `{}`)
	default:
		writeErr(w, 405, "METHOD", "method not allowed")
	}
}
