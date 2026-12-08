package ports

import (
	"context"
	"errors"
)

// ErrWorkspaceNotReady: the workspace did not answer in time.
var ErrWorkspaceNotReady = errors.New("workspace not ready")

// WorkspaceSpec is what a preview workspace is created for.
type WorkspaceSpec struct {
	Ref   RepoRef
	Owner Caller
}

// Workspace is a running preview workspace.
type Workspace struct {
	Ref   RepoRef
	URL   string
	Token string
}

// ExecResult is the outcome of an allow-listed command in the workspace.
type ExecResult struct {
	ExitCode int
	Output   string
	TimedOut bool
}

// PreviewProvider creates live preview workspaces (spec D6).
type PreviewProvider interface {
	Ensure(ctx context.Context, caller Caller, spec WorkspaceSpec) (Workspace, error)
	Destroy(ctx context.Context, caller Caller, ref RepoRef) error
	Agent(ws Workspace) WorkspaceAgent
}

// WorkspaceAgent is the API of the agent inside a workspace.
type WorkspaceAgent interface {
	PutTree(ctx context.Context, tree FileTree) error
	PutFile(ctx context.Context, path string, data []byte) error
	DeleteFile(ctx context.Context, path string) error
	GetFile(ctx context.Context, path string) ([]byte, error)
	ListFiles(ctx context.Context) ([]string, error)
	Exec(ctx context.Context, command string) (ExecResult, error)
	Restart(ctx context.Context) error
	// PreviewLink returns an absolute one-time login URL for the preview.
	PreviewLink(ctx context.Context) (string, error)
	// Logs calls onLine for every dev-server log line until ctx ends.
	Logs(ctx context.Context, onLine func(line string)) error
}
