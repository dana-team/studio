package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
)

// toolWriteFile is the tool that creates or replaces a file; its arguments are streamed.
const toolWriteFile = "write_file"

const (
	maxReadBytes  = 256 << 10
	maxWriteBytes = 1 << 20
	maxCheckTail  = 16 << 10
)

// runner holds one round's state.
type runner struct {
	d       Deps
	files   Files
	emit    Emit
	changed bool
	// pkgDirty: package.json changed since the last install.
	pkgDirty bool
}

// toolError is a mistake in a tool call: it goes back to the model.
type toolError struct{ msg string }

func (e *toolError) Error() string { return e.msg }

func bad(format string, a ...any) error { return &toolError{fmt.Sprintf(format, a...)} }

func schema(s string) json.RawMessage { return json.RawMessage(s) }

func toolDefs() []ports.ToolDef {
	pathProp := `"path":{"type":"string","description":"Path relative to the app's root, such as web/pages/Home.tsx"}`
	return []ports.ToolDef{
		{Name: "list_files", Description: "List every file of the app.", Parameters: schema(`{"type":"object","properties":{},"additionalProperties":false}`)},
		{Name: "read_file", Description: "Read one file of the app.", Parameters: schema(`{"type":"object","properties":{` + pathProp + `},"required":["path"],"additionalProperties":false}`)},
		{Name: toolWriteFile, Description: "Create or replace one file with its full content.", Parameters: schema(`{"type":"object","properties":{` + pathProp + `,"content":{"type":"string","description":"The whole new content of the file"}},"required":["path","content"],"additionalProperties":false}`)},
		{Name: "delete_file", Description: "Delete one file.", Parameters: schema(`{"type":"object","properties":{` + pathProp + `},"required":["path"],"additionalProperties":false}`)},
		{Name: "run_check", Description: "Run one of the app's checks and see its output.", Parameters: schema(`{"type":"object","properties":{"check":{"type":"string","description":"The check to run, such as typecheck, test or build"}},"required":["check"],"additionalProperties":false}`)},
		{Name: "add_entity", Description: "Add a data entity to rcs-app.yaml.", Parameters: schema(`{"type":"object","properties":{"name":{"type":"string","description":"PascalCase entity name"},"fields":{"type":"object","description":"Field name to {type, required?, enum?}; type is string, number, boolean, datetime or json","additionalProperties":{"type":"object","properties":{"type":{"type":"string","enum":["string","number","boolean","datetime","json"]},"required":{"type":"boolean"},"enum":{"type":"array","items":{"type":"string"}}},"required":["type"]}}},"required":["name","fields"],"additionalProperties":false}`)},
		{Name: "add_function", Description: "Add a backend function to rcs-app.yaml.", Parameters: schema(`{"type":"object","properties":{"name":{"type":"string","description":"kebab-case function name; its code goes in functions/<name>/index.ts"},"triggers":{"type":"array","items":{"type":"object","properties":{"type":{"type":"string","enum":["http","cron"]},"method":{"type":"string"},"path":{"type":"string"},"schedule":{"type":"string"}},"required":["type"]}}},"required":["name","triggers"],"additionalProperties":false}`)},
		{Name: "finish", Description: "End the round: runs every check; when one fails, you get its output and keep working.", Parameters: schema(`{"type":"object","properties":{"summary":{"type":"string","description":"One paragraph for the person who asked: what changed and what they should know"}},"required":["summary"],"additionalProperties":false}`)},
	}
}

// call runs one tool call. It returns the text for the model, the finish
// outcome for a finish call, and an error only when the round must stop.
func (rn *runner) call(ctx context.Context, tc ports.ToolCall) (string, *finishOutcome, error) {
	ev := map[string]any{"id": tc.ID, "name": tc.Name}
	var args struct {
		Path     string                    `json:"path"`
		Content  *string                   `json:"content"`
		Check    string                    `json:"check"`
		Name     string                    `json:"name"`
		Fields   map[string]manifest.Field `json:"fields"`
		Triggers []manifest.Trigger        `json:"triggers"`
		Summary  string                    `json:"summary"`
	}
	raw := tc.Arguments
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	err := json.Unmarshal([]byte(raw), &args)
	if err == nil && args.Path != "" {
		ev["path"] = args.Path
	}
	rn.emit("tool.call", ev, true)
	if err != nil {
		err = bad("the arguments are not valid JSON: %v", err)
	}

	var out string
	var fin *finishOutcome
	if err == nil {
		switch tc.Name {
		case "list_files":
			out = fileList(rn.files.Tree())
		case "read_file":
			out, err = rn.readFile(args.Path)
		case toolWriteFile:
			if args.Content == nil {
				err = bad("content is missing")
				break
			}
			out, err = rn.writeFile(ctx, args.Path, []byte(*args.Content))
		case "delete_file":
			out, err = rn.deleteFile(ctx, args.Path)
		case "run_check":
			out, err = rn.runCheck(ctx, args.Check)
		case "add_entity":
			out, err = rn.editManifest(ctx, func(src []byte) ([]byte, error) {
				return manifest.AddEntity(src, manifest.Entity{Name: args.Name, Fields: args.Fields})
			})
		case "add_function":
			out, err = rn.editManifest(ctx, func(src []byte) ([]byte, error) {
				return manifest.AddFunction(src, manifest.Function{Name: args.Name, Triggers: args.Triggers})
			})
		case "finish":
			out, fin, err = rn.finish(ctx, args.Summary)
		default:
			err = bad("there is no tool named %q", tc.Name)
		}
	}
	var te *toolError
	if errors.As(err, &te) {
		rn.emit("tool.error", map[string]any{"name": tc.Name, "message": te.msg}, true)
		b, _ := json.Marshal(map[string]string{"error": te.msg})
		return string(b), nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	return out, fin, nil
}

func (rn *runner) readFile(p string) (string, error) {
	p, err := CleanPath(p)
	if err != nil {
		return "", bad("%v", err)
	}
	data, ok := rn.files.Tree()[p]
	if !ok {
		return "", bad("%s does not exist; list_files shows the app's files", p)
	}
	if len(data) > maxReadBytes {
		return string(data[:maxReadBytes]) + fmt.Sprintf("\n\n[truncated: %s is %d bytes; only the first %d are shown]", p, len(data), maxReadBytes), nil
	}
	return string(data), nil
}

// writable applies CleanPath and the template's rules.
func (rn *runner) writable(p string) (string, error) {
	p, err := CleanPath(p)
	if err != nil {
		return "", bad("%v", err)
	}
	if err := rn.d.Template.Writable(p); err != nil {
		return "", bad("%v", err)
	}
	return p, nil
}

func (rn *runner) writeFile(ctx context.Context, p string, data []byte) (string, error) {
	if len(data) > maxWriteBytes {
		return "", bad("the content is %d bytes; a file may be at most %d", len(data), maxWriteBytes)
	}
	p, err := rn.writable(p)
	if err != nil {
		return "", err
	}
	if err := collision(rn.files.Tree(), p); err != nil {
		return "", err
	}
	if err := rn.d.Template.CheckContent(p, data); err != nil {
		return "", bad("%v", err)
	}
	if err := rn.put(ctx, p, data); err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %s (%d bytes)", p, len(data)), nil
}

// collision refuses a path that is a directory of the tree, or lies under
// one of its files: a tree cannot hold both, and the workspace refuses it.
func collision(tree ports.FileTree, p string) error {
	for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
		if _, ok := tree[dir]; ok {
			return bad("%s is a file, so %s cannot be written under it; delete it first", dir, p)
		}
	}
	for q := range tree {
		if strings.HasPrefix(q, p+"/") {
			return bad("%s is a directory (it holds %s); write a file inside it", p, q)
		}
	}
	return nil
}

// put writes an already checked file to the session and the workspace.
func (rn *runner) put(ctx context.Context, p string, data []byte) error {
	if old, ok := rn.files.Tree()[p]; ok && bytes.Equal(old, data) {
		return nil
	}
	if err := rn.files.Write(p, data); err != nil {
		return err
	}
	rn.changed = true
	if p == "package.json" {
		rn.pkgDirty = true
	}
	if err := rn.d.Workspace.PutFile(ctx, p, data); err != nil {
		return fmt.Errorf("%w: writing %s: %w", ErrWorkspace, p, err)
	}
	rn.emit("file.written", map[string]any{"path": p, "bytes": len(data)}, true)
	return nil
}

func (rn *runner) deleteFile(ctx context.Context, p string) (string, error) {
	p, err := rn.writable(p)
	if err != nil {
		return "", err
	}
	if _, ok := rn.files.Tree()[p]; !ok {
		return "", bad("%s does not exist", p)
	}
	if err := rn.files.Delete(p); err != nil {
		return "", err
	}
	rn.changed = true
	if p == "package.json" {
		rn.pkgDirty = true
	}
	if err := rn.d.Workspace.DeleteFile(ctx, p); err != nil && !errors.Is(err, ports.ErrNotFound) {
		return "", fmt.Errorf("%w: deleting %s: %w", ErrWorkspace, p, err)
	}
	rn.emit("file.deleted", map[string]any{"path": p}, true)
	return "deleted " + p, nil
}

func (rn *runner) editManifest(ctx context.Context, edit func([]byte) ([]byte, error)) (string, error) {
	src, ok := rn.files.Tree()[manifestPath]
	if !ok {
		return "", bad("%s does not exist", manifestPath)
	}
	next, err := edit(src)
	if err != nil {
		return "", bad("%s was not changed: %v", manifestPath, err)
	}
	if err := rn.put(ctx, manifestPath, next); err != nil {
		return "", err
	}
	return "updated " + manifestPath + ":\n" + string(next), nil
}

func (rn *runner) runCheck(ctx context.Context, name string) (string, error) {
	if !slices.Contains(rn.d.Template.Checks(), name) {
		return "", bad("unknown check %q; the checks are %s", name, strings.Join(rn.d.Template.Checks(), ", "))
	}
	if f, err := rn.install(ctx); err != nil {
		return "", err
	} else if f != nil {
		return failureText([]CheckFailure{*f}), nil
	}
	f, err := rn.check(ctx, name)
	if err != nil {
		return "", err
	}
	if f != nil {
		return fmt.Sprintf("%s failed (%s):\n%s", name, exitText(f.ExitCode, f.TimedOut), f.Output), nil
	}
	return name + " passed", nil
}

// install runs the template's install command when package.json changed.
func (rn *runner) install(ctx context.Context) (*CheckFailure, error) {
	if !rn.pkgDirty {
		return nil, nil
	}
	f, err := rn.check(ctx, rn.d.Template.InstallCommand())
	if err == nil && f == nil {
		rn.pkgDirty = false
	}
	return f, err
}

// check runs one command in the workspace; a nil failure means it passed.
func (rn *runner) check(ctx context.Context, name string) (*CheckFailure, error) {
	rn.emit("check.started", map[string]any{"name": name}, true)
	res, err := rn.d.Workspace.Exec(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("%w: running %s: %w", ErrWorkspace, name, err)
	}
	t := tail(res.Output, maxCheckTail)
	rn.emit("check.finished", map[string]any{"name": name, "exitCode": res.ExitCode, "timedOut": res.TimedOut, "outputTail": t}, true)
	if res.ExitCode == 0 && !res.TimedOut {
		return nil, nil
	}
	return &CheckFailure{Check: name, ExitCode: res.ExitCode, TimedOut: res.TimedOut, Output: t}, nil
}

// tail keeps the last n bytes of s, starting at a whole UTF-8 character.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for i := 0; i < len(s) && i < 4; i++ {
		if s[i]&0xC0 != 0x80 {
			return "[…]" + s[i:]
		}
	}
	return "[…]" + s
}
