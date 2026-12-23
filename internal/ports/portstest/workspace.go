package portstest

import (
	"context"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/dana-team/studio/internal/ports"
)

// Preview is a fake PreviewProvider with one Agent per app.
type Preview struct {
	mu        sync.Mutex
	Agents    map[string]*Agent
	Ensures   int
	Destroyed []ports.RepoRef
	// DestroyedBy is the caller of each Destroy.
	DestroyedBy []ports.Caller
	// EnsureErr, when set, decides Ensure's error for each call.
	EnsureErr func(n int, c ports.Caller) error
	// EnsureWait, when set, runs in each Ensure with its context, e.g. to
	// block until the caller cancels; its error is Ensure's.
	EnsureWait func(ctx context.Context) error
}

func NewPreview() *Preview { return &Preview{Agents: map[string]*Agent{}} }

func (p *Preview) Ensure(ctx context.Context, c ports.Caller, spec ports.WorkspaceSpec) (ports.Workspace, error) {
	p.mu.Lock()
	p.Ensures++
	n, hook, wait := p.Ensures, p.EnsureErr, p.EnsureWait
	p.mu.Unlock()
	// The hook runs unlocked, so a test can block one Ensure while another runs.
	if hook != nil {
		if err := hook(n, c); err != nil {
			return ports.Workspace{}, err
		}
	}
	if wait != nil {
		if err := wait(ctx); err != nil {
			return ports.Workspace{}, err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	id := spec.Ref.ID()
	if p.Agents[id] == nil {
		p.Agents[id] = NewAgent()
	}
	return ports.Workspace{Ref: spec.Ref, URL: "https://ws.example.com/" + id, Token: "ws-token-" + spec.Ref.App}, nil
}

func (p *Preview) Destroy(ctx context.Context, c ports.Caller, ref ports.RepoRef) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Destroyed = append(p.Destroyed, ref)
	p.DestroyedBy = append(p.DestroyedBy, c)
	delete(p.Agents, ref.ID())
	return nil
}

func (p *Preview) Agent(ws ports.Workspace) ports.WorkspaceAgent {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Agents[ws.Ref.ID()] == nil {
		p.Agents[ws.Ref.ID()] = NewAgent()
	}
	return p.Agents[ws.Ref.ID()]
}

// AgentFor returns the app's agent, or nil.
func (p *Preview) AgentFor(ref ports.RepoRef) *Agent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Agents[ref.ID()]
}

// Agent is a fake WorkspaceAgent holding files in memory.
type Agent struct {
	mu       sync.Mutex
	Files    ports.FileTree
	PutTrees int
	Execs    []string
	// Results per command, consumed in order; the last one repeats.
	Results   map[string][]ports.ExecResult
	LogLines  []string
	LinkCount int
	// PutFileErr, when set, fails every PutFile.
	PutFileErr error
	// LogStreams counts Logs calls still following the log.
	LogStreams atomic.Int32
}

func NewAgent() *Agent {
	return &Agent{Files: ports.FileTree{}, Results: map[string][]ports.ExecResult{}}
}

func (a *Agent) PutTree(ctx context.Context, t ports.FileTree) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.PutTrees++
	a.Files = maps.Clone(t)
	return nil
}

func (a *Agent) PutFile(ctx context.Context, p string, data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.PutFileErr != nil {
		return a.PutFileErr
	}
	a.Files[p] = data
	return nil
}

func (a *Agent) DeleteFile(ctx context.Context, p string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.Files, p)
	return nil
}

func (a *Agent) GetFile(ctx context.Context, p string) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if b, ok := a.Files[p]; ok {
		return b, nil
	}
	return nil, ports.ErrNotFound
}

func (a *Agent) ListFiles(ctx context.Context) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Sorted(maps.Keys(a.Files)), nil
}

func (a *Agent) Exec(ctx context.Context, cmd string) (ports.ExecResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Execs = append(a.Execs, cmd)
	rs := a.Results[cmd]
	if len(rs) == 0 {
		return ports.ExecResult{Output: cmd + " ok"}, nil
	}
	if len(rs) > 1 {
		a.Results[cmd] = rs[1:]
	}
	return rs[0], nil
}

func (a *Agent) PreviewLink(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.LinkCount++
	return "https://ws.example.com/_ws/login?ticket=" + string(rune('a'+a.LinkCount)), nil
}

func (a *Agent) Logs(ctx context.Context, onLine func(string)) error {
	a.LogStreams.Add(1)
	defer a.LogStreams.Add(-1)
	a.mu.Lock()
	lines := slices.Clone(a.LogLines)
	a.mu.Unlock()
	for _, l := range lines {
		onLine(l)
	}
	<-ctx.Done()
	return ctx.Err()
}

// Snapshot returns a copy of the agent's files.
func (a *Agent) Snapshot() ports.FileTree {
	a.mu.Lock()
	defer a.mu.Unlock()
	return maps.Clone(a.Files)
}

var (
	_ ports.PreviewProvider = (*Preview)(nil)
	_ ports.WorkspaceAgent  = (*Agent)(nil)
)
