package workspacecapp

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dana-team/studio/internal/ports"
)

// Timeouts for the agent API: exec covers the agent's own 5 minute limit.
const (
	requestTimeout = 30 * time.Second
	execTimeout    = 6 * time.Minute
)

// maxAnswerBytes caps an agent answer that studio reads whole (a file, a
// listing, an exec result). The workspace runs generated code, so its
// answers are not trusted to be small. A var for tests.
var maxAnswerBytes int64 = 32 << 20

// agentClient calls the workspace agent's /_ws API (plan 2).
type agentClient struct {
	base  string
	token string
	hc    *http.Client
}

func newAgentClient(base, token string, hc *http.Client) *agentClient {
	return &agentClient{base: strings.TrimRight(base, "/"), token: token, hc: hc}
}

// AgentError is a non-2xx answer of the agent.
type AgentError struct {
	Status  int
	Message string
}

func (e *AgentError) Error() string {
	return fmt.Sprintf("workspace agent: HTTP %d: %s", e.Status, e.Message)
}

func filePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return "/_ws/files/" + strings.Join(parts, "/")
}

// do sends one request with timeout (0: none) and decodes a JSON answer into out.
func (a *agentClient) do(ctx context.Context, timeout time.Duration, method, path string, body io.Reader, out any) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	resp, err := a.open(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes+1))
	if err != nil {
		return fmt.Errorf("workspace agent: %w", err)
	}
	if int64(len(b)) > maxAnswerBytes {
		return fmt.Errorf("workspace agent: %s %s: the answer is over %d bytes", method, path, maxAnswerBytes)
	}
	if p, ok := out.(*[]byte); ok {
		*p = b
		return nil
	}
	return json.Unmarshal(b, out)
}

func (a *agentClient) open(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := a.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("workspace agent: %w", err)
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var e struct{ Error string }
	msg := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		msg = e.Error
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %w", ports.ErrNotFound, &AgentError{Status: resp.StatusCode, Message: msg})
	}
	return nil, &AgentError{Status: resp.StatusCode, Message: msg}
}

// PutTree replaces the project (except node_modules) with tree, as a gzip tar
// of regular files, mode 0644, in path order.
func (a *agentClient) PutTree(ctx context.Context, tree ports.FileTree) error {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	paths := make([]string, 0, len(tree))
	for p := range tree {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		h := &tar.Header{Name: p, Mode: 0o644, Size: int64(len(tree[p])), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := tw.Write(tree[p]); err != nil {
			return err
		}
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		return err
	}
	return a.do(ctx, requestTimeout, http.MethodPut, "/_ws/tree", &buf, nil)
}

func (a *agentClient) PutFile(ctx context.Context, path string, data []byte) error {
	return a.do(ctx, requestTimeout, http.MethodPut, filePath(path), bytes.NewReader(data), nil)
}

// DeleteFile removes a file; a missing file is fine.
func (a *agentClient) DeleteFile(ctx context.Context, path string) error {
	err := a.do(ctx, requestTimeout, http.MethodDelete, filePath(path), nil, nil)
	if errors.Is(err, ports.ErrNotFound) {
		return nil
	}
	return err
}

// GetFile returns a file, or ports.ErrNotFound.
func (a *agentClient) GetFile(ctx context.Context, path string) ([]byte, error) {
	var b []byte
	err := a.do(ctx, requestTimeout, http.MethodGet, filePath(path), nil, &b)
	return b, err
}

func (a *agentClient) ListFiles(ctx context.Context) ([]string, error) {
	var out struct {
		Files []string `json:"files"`
	}
	err := a.do(ctx, requestTimeout, http.MethodGet, "/_ws/files", nil, &out)
	return out.Files, err
}

// agentInfo is GET /_ws/info: who the preview runs as.
type agentInfo struct {
	PreviewUser   string   `json:"previewUser"`
	PreviewGroups []string `json:"previewGroups"`
}

// errOldRevision: the workspace still runs as its previous owner.
var errOldRevision = errors.New("the workspace still runs as its previous owner")

func (a *agentClient) Info(ctx context.Context) (agentInfo, error) {
	var out agentInfo
	err := a.do(ctx, requestTimeout, http.MethodGet, "/_ws/info", nil, &out)
	return out, err
}

func (a *agentClient) Exec(ctx context.Context, command string) (ports.ExecResult, error) {
	body, _ := json.Marshal(map[string]string{"command": command})
	var out struct {
		ExitCode int    `json:"exitCode"`
		Output   string `json:"output"`
		TimedOut bool   `json:"timedOut"`
	}
	if err := a.do(ctx, execTimeout, http.MethodPost, "/_ws/exec", bytes.NewReader(body), &out); err != nil {
		return ports.ExecResult{}, err
	}
	return ports.ExecResult{ExitCode: out.ExitCode, Output: out.Output, TimedOut: out.TimedOut}, nil
}

func (a *agentClient) Restart(ctx context.Context) error {
	return a.do(ctx, requestTimeout, http.MethodPost, "/_ws/restart", nil, nil)
}

// PreviewLink returns the absolute one-time login URL.
func (a *agentClient) PreviewLink(ctx context.Context) (string, error) {
	var out struct {
		Path string `json:"path"`
	}
	if err := a.do(ctx, requestTimeout, http.MethodPost, "/_ws/preview-link", nil, &out); err != nil {
		return "", err
	}
	if !strings.HasPrefix(out.Path, "/") {
		return "", fmt.Errorf("workspace agent: unexpected preview link %q", out.Path)
	}
	return a.base + out.Path, nil
}

// Logs follows the dev-server log until ctx ends; that end is not an error.
func (a *agentClient) Logs(ctx context.Context, onLine func(string)) error {
	resp, err := a.open(ctx, http.MethodGet, "/_ws/logs", nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if line, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			onLine(line)
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("workspace agent logs: %w", err)
	}
	return errors.New("workspace agent logs: stream ended")
}

var _ ports.WorkspaceAgent = (*agentClient)(nil)
