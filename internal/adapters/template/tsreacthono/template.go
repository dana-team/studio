// Package tsreacthono is the ts-react-hono template: a React + Hono app on
// Node 24, packed into the studio image by scripts/pack-template.mjs.
package tsreacthono

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

// ID is the template's name in rcs-app.yaml.
const ID = "ts-react-hono"

// Options are the adapter's settings under template.options.
type Options struct {
	// Dir is the packed template (scripts/pack-template.mjs output).
	Dir string `yaml:"dir"`
	// NPMRegistry is the npm mirror apps install from, in builds and previews.
	NPMRegistry string `yaml:"npmRegistry"`
	// BaseImage is the mirrored Node 24 image apps build from and run on.
	BaseImage string `yaml:"baseImage"`
}

// Template implements ports.Template.
type Template struct {
	opts    Options
	version string
	prompt  string
	// scripts is package.json's scripts: the checks, which no app changes.
	scripts map[string]any
}

func init() {
	registry.Register("template", ID, func(_ registry.Deps, n yaml.Node) (ports.Template, error) {
		var o Options
		if err := n.Decode(&o); err != nil {
			return nil, fmt.Errorf("template.options: %w", err)
		}
		return New(o)
	})
}

// New checks the packed template under o.Dir and reads its version and rules.
func New(o Options) (*Template, error) {
	if o.Dir == "" {
		o.Dir = "/opt/studio/templates/ts-react-hono"
	}
	if o.NPMRegistry == "" || o.BaseImage == "" {
		return nil, errors.New("template.options.npmRegistry and template.options.baseImage are required")
	}
	if _, err := os.Stat(filepath.Join(o.Dir, "package-lock.json")); err != nil {
		return nil, fmt.Errorf("template %s has no package-lock.json: template is not packed; run scripts/pack-template.mjs", o.Dir)
	}
	src, err := os.ReadFile(filepath.Join(o.Dir, "rcs-app.yaml"))
	if err != nil {
		return nil, fmt.Errorf("template: %w", err)
	}
	m, err := manifest.Parse(src)
	if err != nil {
		return nil, fmt.Errorf("template rcs-app.yaml: %w", err)
	}
	if m.Spec.Template.Name != ID {
		return nil, fmt.Errorf("template %s is %q, not %s", o.Dir, m.Spec.Template.Name, ID)
	}
	rules, err := os.ReadFile(filepath.Join(o.Dir, "AGENTS.md"))
	if err != nil {
		return nil, fmt.Errorf("template: %w", err)
	}
	scripts, err := packageScripts(filepath.Join(o.Dir, "package.json"))
	if err != nil {
		return nil, err
	}
	return &Template{opts: o, version: m.Spec.Template.Version, prompt: string(rules) + toolRules, scripts: scripts}, nil
}

func packageScripts(file string) (map[string]any, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("template: %w", err)
	}
	var pkg struct {
		Scripts map[string]any `json:"scripts"`
	}
	if err := json.Unmarshal(b, &pkg); err != nil || len(pkg.Scripts) == 0 {
		return nil, fmt.Errorf("template %s has no scripts", file)
	}
	return pkg.Scripts, nil
}

// CheckContent refuses a package.json whose scripts differ from the
// template's: they are the typecheck, test and build checks.
func (t *Template) CheckContent(p string, data []byte) error {
	if p != "package.json" {
		return nil
	}
	var pkg struct {
		Scripts map[string]any `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return fmt.Errorf("package.json is not valid JSON: %v", err)
	}
	if !reflect.DeepEqual(pkg.Scripts, t.scripts) {
		return errors.New("package.json scripts are the template's checks and may not be changed (AGENTS.md rule 1); keep \"scripts\" exactly as it is and change only dependencies")
	}
	return nil
}

func (t *Template) ID() string             { return ID }
func (t *Template) Version() string        { return t.version }
func (t *Template) SystemPrompt() string   { return t.prompt }
func (t *Template) Checks() []string       { return []string{"typecheck", "test", "build"} }
func (t *Template) InstallCommand() string { return "install" }
func (t *Template) GeneratedPaths() []string {
	return []string{"package-lock.json", "functions/*/dist/index.js", "functions/*/dist/package.json"}
}

// skipped reports a packed path that is not part of an app: dependencies,
// local data, and the server build (function bundles under
// functions/*/dist are committed, so only the top dist/ is skipped).
func skipped(p string, dir bool) bool {
	base := path.Base(p)
	return dir && (base == "node_modules" || base == ".data" || p == "dist" || strings.HasPrefix(base, ".test-"))
}

var (
	baseImageArg = regexp.MustCompile(`(?m)^ARG BASE_IMAGE(=.*)?$`)
	registryArg  = regexp.MustCompile(`(?m)^ARG NPM_REGISTRY(=.*)?$`)
)

// Skeleton is the packed template with the app's name, registry and base image.
func (t *Template) Skeleton(app string) (ports.FileTree, error) {
	files := ports.FileTree{}
	root := os.DirFS(t.opts.Dir)
	err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		if skipped(p, d.IsDir()) {
			return fs.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := fs.ReadFile(root, p)
		files[p] = b
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("template: %w", err)
	}
	if files["rcs-app.yaml"], err = manifest.SetName(files["rcs-app.yaml"], app); err != nil {
		return nil, err
	}
	df := files["Dockerfile"]
	for _, a := range []struct {
		re   *regexp.Regexp
		name string
		val  string
	}{{baseImageArg, "BASE_IMAGE", t.opts.BaseImage}, {registryArg, "NPM_REGISTRY", t.opts.NPMRegistry}} {
		if !a.re.Match(df) {
			return nil, fmt.Errorf("template Dockerfile has no ARG %s line", a.name)
		}
		df = a.re.ReplaceAllLiteral(df, []byte("ARG "+a.name+"="+a.val))
	}
	files["Dockerfile"] = df
	files[".npmrc"] = []byte("registry=" + t.opts.NPMRegistry + "\n")
	return files, nil
}

// protected are the files AGENTS.md rule 1 keeps from the agent, plus those
// only the build or studio writes.
var protected = []string{
	"Dockerfile", "tsconfig.json", "web/vite.config.ts", "server/main.ts", "server/production.ts", "server/dev.ts",
	".npmrc", "package-lock.json",
}

// Writable refuses paths outside the app and the files the agent may not change.
func (t *Template) Writable(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Errorf("%q is not a path inside the app", p)
	}
	parts := strings.Split(p, "/")
	switch {
	case parts[0] == ".git" || parts[0] == "node_modules":
		return fmt.Errorf("%s is not part of the app's source", p)
	case parts[0] == "scripts":
		return fmt.Errorf("%s is part of the template and may not be changed (AGENTS.md rule 1)", p)
	case len(parts) >= 3 && parts[0] == "functions" && parts[2] == "dist":
		return fmt.Errorf("%s is written by the build (npm run build), not by hand", p)
	}
	for _, f := range protected {
		if p == f {
			return fmt.Errorf("%s is part of the template and may not be changed (AGENTS.md rule 1)", p)
		}
	}
	return nil
}

var _ ports.Template = (*Template)(nil)
