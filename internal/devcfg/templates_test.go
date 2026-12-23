package devcfg

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

func TestTemplatesBuildWithSharedBuilder(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "project")
	if err := os.MkdirAll(proj, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		DevEnabled: true, DevProjectDir: proj, DevCandidatePath: filepath.Join(proj, "dist", "bundle.js"),
		DevToolsDir: toolsDirForTest(t),
	}
	toolsDirForTest(t)
	if _, err := os.Stat(filepath.Join(cfg.DevToolsDir, "build-config.mjs")); err != nil {
		t.Fatalf("tools dir wrong: %v", err)
	}
	cfg.APIIndexPath = filepath.Join(root, "no-index.json")
	for _, name := range TemplateNames() {
		res, err := ScaffoldTarget(cfg, name, "src/"+name+".ts")
		if err != nil || res["scaffolded"] != true {
			t.Fatalf("scaffold template %s failed: %v %v", name, res, err)
		}
		b := &Builder{Cfg: cfg}
		built, err := b.Build(context.Background(), "src/"+name+".ts")
		if err != nil || built["built"] != true {
			t.Fatalf("template %s did not compile/bundle via shared Builder: %v", name, err)
		}
		full, err := TemplateByNameForConfig(cfg, name)
		if err != nil {
			t.Fatal(err)
		}
		if full["code"] == "" || full["purpose"] == "" || full["registration"] == "" || full["cleanup"] == "" || full["dtsVersion"] == "" {
			t.Fatalf("template %s missing required metadata: %+v", name, full)
		}
	}
}

func toolsDirForTest(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "..", "tools"))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func TestScaffoldRefusesOverwriteTraversalSymlink(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "project")
	os.MkdirAll(filepath.Join(proj, "src"), 0700)
	outside := filepath.Join(root, "outside")
	os.MkdirAll(outside, 0700)
	cfg := config.Config{DevEnabled: true, DevProjectDir: proj}
	os.WriteFile(filepath.Join(outside, "secret.ts"), []byte("do not touch"), 0600)
	// Symlinked directory inside project pointing outside.
	if err := os.Symlink(outside, filepath.Join(proj, "src", "linked")); err != nil {
		t.Fatal(err)
	}
	// Symlinked file target inside src pointing outside.
	if err := os.Symlink(filepath.Join(outside, "secret.ts"), filepath.Join(proj, "src", "symfile.ts")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		target string
		code   string
	}{
		{"../evil.ts", "INVALID_ARGUMENT"},
		{"src/../../evil.ts", "INVALID_ARGUMENT"},
		{"/abs/path/evil.ts", "INVALID_ARGUMENT"},
		{"src/not-ts.txt", "INVALID_ARGUMENT"},
		{"src/linked/evil.ts", "INVALID_ARGUMENT"},
		{"src/symfile.ts", "INVALID_ARGUMENT"},
	} {
		_, err := ScaffoldTarget(cfg, "timer", tc.target)
		ce := &protocol.CodedError{}
		if !errors.As(err, &ce) || ce.Code != tc.code {
			t.Fatalf("target %s: expected %s, got %v", tc.target, tc.code, err)
		}
	}
	// Unknown template rejected.
	if _, err := ScaffoldTarget(cfg, "no-such-template", "src/ok.ts"); err == nil {
		t.Fatal("unknown template must fail")
	}
	// Overwrite refused.
	if _, err := ScaffoldTarget(cfg, "timer", "src/dup.ts"); err != nil {
		t.Fatal(err)
	}
	if _, err := ScaffoldTarget(cfg, "hotkey-focus", "src/dup.ts"); !codedIs(err, "SCAFFOLD_TARGET_EXISTS") {
		t.Fatalf("expected SCAFFOLD_TARGET_EXISTS, got %v", err)
	}
	// Existing file content unchanged.
	b, _ := os.ReadFile(filepath.Join(proj, "src", "dup.ts"))
	if string(b) != asString(mustTemplateCode(t, cfg, "timer")) {
		t.Fatal("existing file was overwritten by second scaffold")
	}
	// Nested new directory created cleanly with 0700.
	if _, err := ScaffoldTarget(cfg, "hotkey-focus", "src/sub/nested.ts"); err != nil {
		t.Fatalf("nested new target failed: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(proj, "src", "sub")); err != nil || fi.Mode().Perm() != 0700 {
		t.Fatalf("created subdir permissions wrong: %v", err)
	}
}

func mustTemplateCode(t *testing.T, cfg config.Config, name string) any {
	t.Helper()
	tpl, err := TemplateByNameForConfig(cfg, name)
	if err != nil {
		t.Fatal(err)
	}
	return tpl["code"]
}

func TestCapabilitiesShapeAndNoSecrets(t *testing.T) {
	cfg := config.Config{
		DevEnabled: false, LayoutEnabled: true, HS2Path: "/nonexistent/hs2",
		DevProjectDir: "/secret/path", DevTestConfigDir: "/secret/test",
	}
	out := BuildCapabilities(context.Background(), cfg, t.TempDir(), "bundle-hash-123")
	if out["bundleId"] != "bundle-hash-123" || out["hs2VersionError"] == "" {
		t.Fatalf("capabilities basic fields wrong: %+v", out)
	}
	feats := out["features"].(map[string]any)
	if feats["layoutEnabled"] != true || feats["devEnabled"] != false {
		t.Fatalf("features flags wrong: %+v", feats)
	}
	diag := out["diagnostics"].(map[string]any)
	if diag["unhandledAsyncErrors"] != "unavailable" {
		t.Fatal("unhandledAsyncErrors must be reported unavailable")
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "/secret/path") || strings.Contains(string(b), "credentialHash") {
		t.Fatalf("capabilities leaked sensitive config paths: %s", b)
	}
}
