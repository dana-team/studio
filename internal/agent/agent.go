package agent

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
)

var (
	// ErrStepLimit: the round used more tool calls than allowed, or the model
	// twice answered without calling a tool.
	ErrStepLimit = errors.New("agent step limit reached")
	// ErrChecksFailed: the checks still failed after the allowed finishes.
	// The error is a *ChecksError with the last outputs.
	ErrChecksFailed = errors.New("checks failed")
	// ErrModel wraps an error from the model provider.
	ErrModel = errors.New("model error")
	// ErrWorkspace wraps an error from the workspace agent: a write, a
	// command or a read that the model cannot fix by trying again.
	ErrWorkspace = errors.New("workspace error")
)

// CheckFailure is one failed check and the tail of its output.
type CheckFailure struct {
	Check    string
	ExitCode int
	TimedOut bool
	Output   string
}

// ChecksError is ErrChecksFailed with the failures of the last finish.
type ChecksError struct{ Failures []CheckFailure }

func (e *ChecksError) Error() string {
	names := make([]string, len(e.Failures))
	for i, f := range e.Failures {
		names[i] = f.Check
	}
	return fmt.Sprintf("checks failed: %s", strings.Join(names, ", "))
}

func (e *ChecksError) Is(target error) bool { return target == ErrChecksFailed }

// Files is the session's draft tree plus its overlay of uncommitted changes.
type Files interface {
	Tree() ports.FileTree
	Write(path string, data []byte) error
	Delete(path string) error
}

// Emit sends a round event; persist is false for transient events.
type Emit func(eventType string, data any, persist bool)

// Round is one request to the agent, with the earlier rounds as
// user request / assistant summary pairs.
type Round struct {
	Request string
	History []ports.Message
}

// Result is what a successful round did.
type Result struct {
	Summary string
	Changed bool
}

// Limits bound a round; zero values take the defaults.
type Limits struct {
	MaxSteps         int
	MaxCheckAttempts int
	HistoryRounds    int
	// MaxRoundDuration bounds a round's wall-clock time (default 20m).
	MaxRoundDuration time.Duration
}

// Deps are the ports a round uses.
type Deps struct {
	Model     ports.ModelProvider
	Workspace ports.WorkspaceAgent
	Template  ports.Template
	Limits    Limits
}

func (l Limits) withDefaults() Limits {
	if l.MaxSteps <= 0 {
		l.MaxSteps = 60
	}
	if l.MaxCheckAttempts <= 0 {
		l.MaxCheckAttempts = 3
	}
	if l.HistoryRounds <= 0 {
		l.HistoryRounds = 10
	}
	if l.MaxRoundDuration <= 0 {
		l.MaxRoundDuration = 20 * time.Minute
	}
	return l
}

// Run runs one round: the model edits the app through its tools until a
// finish passes every check, or a limit is reached. Writes go to files and
// the workspace as they happen and are kept when the round fails.
func Run(ctx context.Context, d Deps, r Round, files Files, emit Emit) (Result, error) {
	d.Limits = d.Limits.withDefaults()
	rctx, cancel := context.WithTimeout(ctx, d.Limits.MaxRoundDuration)
	defer cancel()
	res, err := run(rctx, d, r, files, emit)
	if err != nil && ctx.Err() == nil && errors.Is(rctx.Err(), context.DeadlineExceeded) {
		return Result{}, fmt.Errorf("%w: the round ran longer than %s", ErrStepLimit, d.Limits.MaxRoundDuration)
	}
	return res, err
}

func run(ctx context.Context, d Deps, r Round, files Files, emit Emit) (Result, error) {
	rn := &runner{d: d, files: files, emit: emit}
	tree := files.Tree()
	msgs := []ports.Message{{Role: "system", Content: systemPrompt(d.Template, tree)}}
	msgs = append(msgs, history(r.History, d.Limits.HistoryRounds)...)
	msgs = append(msgs, ports.Message{Role: "user", Content: r.Request})
	tools := toolDefs()

	steps, finishes, idle := 0, 0, 0
	for {
		streams := map[int]*fileStream{}
		reply, err := d.Model.Stream(ctx, ports.ChatRequest{Messages: msgs, Tools: tools}, func(dl ports.Delta) {
			if dl.Text != "" {
				emit("model.text", map[string]any{"delta": dl.Text}, false)
			}
			rn.streamDelta(streams, dl)
		})
		if err != nil {
			return Result{}, fmt.Errorf("%w: %w", ErrModel, err)
		}
		reply.Role = "assistant"
		if reply.Truncated {
			// The reply hit the output limit: its tool calls are cut off.
			// None is run; the model is told why, and the history keeps
			// valid (empty) arguments so the endpoint accepts it again.
			reply.Truncated = false
			for i := range reply.ToolCalls {
				reply.ToolCalls[i].Arguments = "{}"
			}
			msgs = append(msgs, reply)
			if len(reply.ToolCalls) == 0 {
				msgs = append(msgs, ports.Message{Role: "user", Content: truncatedText})
			}
			for _, tc := range reply.ToolCalls {
				if steps++; steps > d.Limits.MaxSteps {
					return Result{}, fmt.Errorf("%w: more than %d tool calls", ErrStepLimit, d.Limits.MaxSteps)
				}
				msgs = append(msgs, ports.Message{Role: "tool", ToolCallID: tc.ID, Content: truncatedText})
			}
			continue
		}
		msgs = append(msgs, reply)
		if len(reply.ToolCalls) == 0 {
			if idle++; idle > 1 {
				return Result{}, fmt.Errorf("%w: the model stopped calling tools", ErrStepLimit)
			}
			msgs = append(msgs, ports.Message{Role: "user", Content: reminder})
			continue
		}
		idle = 0
		for _, tc := range reply.ToolCalls {
			if steps++; steps > d.Limits.MaxSteps {
				return Result{}, fmt.Errorf("%w: more than %d tool calls", ErrStepLimit, d.Limits.MaxSteps)
			}
			out, fin, err := rn.call(ctx, tc)
			if err != nil {
				return Result{}, err
			}
			if fin != nil {
				if fin.failures == nil {
					return Result{Summary: fin.summary, Changed: rn.changed}, nil
				}
				if finishes++; finishes >= d.Limits.MaxCheckAttempts {
					return Result{}, &ChecksError{Failures: fin.failures}
				}
			}
			msgs = append(msgs, ports.Message{Role: "tool", ToolCallID: tc.ID, Content: out})
		}
	}
}

// truncatedText answers a reply cut at the model's output limit.
const truncatedText = "your reply was cut at maxTokens (the model's output limit) before this call was complete, so it was not run; write smaller files: split large files into several, or write a file in parts"

// fileStream follows one write_file call while its arguments stream in.
type fileStream struct {
	s       FileStreamer
	path    string
	refused bool
}

func (rn *runner) streamDelta(streams map[int]*fileStream, dl ports.Delta) {
	fs := streams[dl.ToolIndex]
	if fs == nil {
		if dl.ToolName != toolWriteFile {
			return
		}
		fs = &fileStream{}
		streams[dl.ToolIndex] = fs
	}
	if fs.refused {
		return
	}
	p, text := fs.s.Feed(dl.ArgsDelta)
	if p == "" || text == "" {
		return
	}
	if fs.path == "" {
		// Only paths write_file would accept are streamed to the UI.
		clean, err := rn.writable(p)
		if err != nil {
			fs.refused = true
			return
		}
		fs.path = clean
	}
	rn.emit("file.streaming", map[string]any{"path": fs.path, "delta": text}, false)
}

// finishOutcome is the result of a finish call; nil failures means it passed.
type finishOutcome struct {
	summary  string
	failures []CheckFailure
}

// finish installs when package.json changed, runs every check, validates the
// manifest and, when all pass, reads the generated files back.
func (rn *runner) finish(ctx context.Context, summary string) (string, *finishOutcome, error) {
	if strings.TrimSpace(summary) == "" {
		return "", nil, bad("summary is empty; say what you changed")
	}
	if f, err := rn.install(ctx); err != nil {
		return "", nil, err
	} else if f != nil {
		return failureText([]CheckFailure{*f}), &finishOutcome{failures: []CheckFailure{*f}}, nil
	}
	for _, c := range rn.d.Template.Checks() {
		f, err := rn.check(ctx, c)
		if err != nil {
			return "", nil, err
		}
		if f != nil {
			return failureText([]CheckFailure{*f}), &finishOutcome{failures: []CheckFailure{*f}}, nil
		}
	}
	if _, err := manifest.Parse(rn.files.Tree()[manifestPath]); err != nil {
		f := CheckFailure{Check: manifestPath, ExitCode: 1, Output: err.Error()}
		return failureText([]CheckFailure{f}), &finishOutcome{failures: []CheckFailure{f}}, nil
	}
	if err := rn.readGenerated(ctx); err != nil {
		return "", nil, err
	}
	return "finished", &finishOutcome{summary: summary}, nil
}

func failureText(fs []CheckFailure) string {
	var b strings.Builder
	b.WriteString("finish refused: fix these and call finish again.\n")
	for _, f := range fs {
		fmt.Fprintf(&b, "\n%s failed (%s):\n%s\n", f.Check, exitText(f.ExitCode, f.TimedOut), f.Output)
	}
	return b.String()
}

func exitText(code int, timedOut bool) string {
	if timedOut {
		return "timed out"
	}
	return fmt.Sprintf("exit code %d", code)
}

// readGenerated copies the files the build writes from the workspace.
func (rn *runner) readGenerated(ctx context.Context) error {
	listed, err := rn.d.Workspace.ListFiles(ctx)
	if err != nil {
		return fmt.Errorf("listing workspace files: %w", err)
	}
	tree := rn.files.Tree()
	for _, p := range listed {
		// The list comes from the workspace: only clean paths are taken
		// ("functions/../dist/index.js" matches functions/*/dist/index.js).
		if clean, err := CleanPath(p); err != nil || clean != p || !generated(rn.d.Template.GeneratedPaths(), p) {
			continue
		}
		data, err := rn.d.Workspace.GetFile(ctx, p)
		if err != nil {
			return fmt.Errorf("reading %s from the workspace: %w", p, err)
		}
		if old, ok := tree[p]; ok && string(old) == string(data) {
			continue
		}
		if err := rn.files.Write(p, data); err != nil {
			return err
		}
		rn.changed = true
	}
	return nil
}

func generated(patterns []string, p string) bool {
	for _, pat := range patterns {
		if ok, _ := path.Match(pat, p); ok {
			return true
		}
	}
	return false
}
