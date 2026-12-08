package tsreacthono

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dana-team/studio/internal/manifest"
)

// skeletonDir copies testdata/skeleton to a temp dir and adds what packing
// and local builds leave behind, which Skeleton must not return.
func skeletonDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/skeleton")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"node_modules/hono/index.js", "dist/server.js", ".data/app.db", "web/node_modules/x.js"} {
		write(t, dir, p, "x")
	}
	return dir
}

func write(t *testing.T, dir, path, content string) {
	t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newTemplate(t *testing.T, dir string) *Template {
	t.Helper()
	tp, err := New(Options{Dir: dir, NPMRegistry: "https://npm.example.com/", BaseImage: "registry.example.com/mirror/node:24-alpine"})
	if err != nil {
		t.Fatal(err)
	}
	return tp
}

func TestSkeleton_RendersNameRegistryAndImage(t *testing.T) {
	tp := newTemplate(t, skeletonDir(t))
	if tp.ID() != "ts-react-hono" || tp.Version() != "1" {
		t.Fatalf("id %q version %q", tp.ID(), tp.Version())
	}
	files, err := tp.Skeleton("todo")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(files["rcs-app.yaml"])
	if err != nil || m.Metadata.Name != "todo" {
		t.Fatalf("manifest %+v %v", m, err)
	}
	if !strings.Contains(string(files["rcs-app.yaml"]), "# Declares this app") {
		t.Fatal("rcs-app.yaml lost its comments")
	}
	df := string(files["Dockerfile"])
	if !strings.Contains(df, "\nARG BASE_IMAGE=registry.example.com/mirror/node:24-alpine\n") || !strings.Contains(df, "\nARG NPM_REGISTRY=https://npm.example.com/\n") || strings.Contains(df, "node:24-alpine\n\nFROM ${BASE_IMAGE} AS build\nARG NPM_REGISTRY\n") {
		t.Fatalf("Dockerfile:\n%s", df)
	}
	if string(files[".npmrc"]) != "registry=https://npm.example.com/\n" {
		t.Fatalf(".npmrc %q", files[".npmrc"])
	}
	for _, want := range []string{"package.json", "package-lock.json", "AGENTS.md", "server/app.ts", "functions/hello/dist/index.js"} {
		if _, ok := files[want]; !ok {
			t.Errorf("missing %s", want)
		}
	}
	for p := range files {
		if strings.HasPrefix(p, "node_modules/") || strings.Contains(p, "/node_modules/") || strings.HasPrefix(p, "dist/") || strings.HasPrefix(p, ".data/") {
			t.Errorf("unexpected %s", p)
		}
	}
}

func TestSkeleton_UnpackedDirRefused(t *testing.T) {
	dir := skeletonDir(t)
	os.Remove(filepath.Join(dir, "package-lock.json"))
	_, err := New(Options{Dir: dir, NPMRegistry: "https://npm.example.com/", BaseImage: "node:24"})
	if err == nil || !strings.Contains(err.Error(), "run scripts/pack-template.mjs") {
		t.Fatalf("got %v", err)
	}
}

func TestSkeleton_DockerfileWithoutArgLineRefused(t *testing.T) {
	for _, line := range []string{"ARG BASE_IMAGE=node:24-alpine\n", "ARG NPM_REGISTRY\n"} {
		dir := skeletonDir(t)
		df, _ := os.ReadFile(filepath.Join(dir, "Dockerfile"))
		write(t, dir, "Dockerfile", strings.Replace(string(df), line, "", 1))
		if _, err := newTemplate(t, dir).Skeleton("todo"); err == nil || !strings.Contains(err.Error(), strings.SplitN(strings.Fields(line)[1], "=", 2)[0]) {
			t.Fatalf("without %q: %v", line, err)
		}
	}
}

func TestNew_RequiredOptions(t *testing.T) {
	dir := skeletonDir(t)
	for _, o := range []Options{{Dir: dir, BaseImage: "x"}, {Dir: dir, NPMRegistry: "x"}} {
		if _, err := New(o); err == nil {
			t.Fatalf("%+v accepted", o)
		}
	}
}

func TestWritable(t *testing.T) {
	tp := newTemplate(t, skeletonDir(t))
	for _, p := range []string{"scripts/build-functions.mjs", "scripts/x/y.mjs", "Dockerfile", "tsconfig.json", "web/vite.config.ts",
		"server/main.ts", "server/production.ts", "server/dev.ts", ".npmrc", "package-lock.json", "functions/x/dist/index.js", "functions/x/dist/package.json",
		"../etc/passwd", "/abs", "web/../Dockerfile", ".git/config", ""} {
		if tp.Writable(p) == nil {
			t.Errorf("%q should be refused", p)
		}
	}
	for _, p := range []string{"web/src/App.tsx", "functions/x/index.ts", "rcs-app.yaml", "server/app.ts", "shared/entities.ts", "test/app.test.ts", "package.json"} {
		if err := tp.Writable(p); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
	}
}

func TestFixedLists(t *testing.T) {
	tp := newTemplate(t, skeletonDir(t))
	if strings.Join(tp.Checks(), ",") != "typecheck,test,build" || tp.InstallCommand() != "install" ||
		strings.Join(tp.GeneratedPaths(), ",") != "package-lock.json,functions/*/dist/index.js,functions/*/dist/package.json" {
		t.Fatalf("%v %v %v", tp.Checks(), tp.InstallCommand(), tp.GeneratedPaths())
	}
	sp := tp.SystemPrompt()
	if !strings.HasPrefix(sp, "# Rules for changing this app") || !strings.Contains(sp, "run_check") || !strings.Contains(sp, "finish") {
		t.Fatalf("prompt:\n%s", sp)
	}
}
