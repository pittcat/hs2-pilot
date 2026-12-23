package devcfg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

func setupBuilderProject(t *testing.T) (Builder, string, string) {
	t.Helper()
	root := t.TempDir()
	proj := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(proj, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	src := `declare const __HS2PILOT_BUILD_ID__: string;
export const BUILD_ID = typeof __HS2PILOT_BUILD_ID__ === 'string' ? __HS2PILOT_BUILD_ID__ : 'unversioned';
export function start(): { buildId: string } { return { buildId: BUILD_ID }; }
`
	if err := os.WriteFile(filepath.Join(proj, "src", "bundle.ts"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	cand := filepath.Join(proj, "dist", "bundle.js")
	// Seed an existing candidate to verify failed builds preserve it.
	if err := os.MkdirAll(filepath.Dir(cand), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cand, []byte("OLD_CANDIDATE"), 0600); err != nil {
		t.Fatal(err)
	}
	toolsDir, err := filepath.Abs(filepath.Join("..", "..", "tools"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		DevEnabled: true, DevProjectDir: proj, DevCandidatePath: cand, DevEntry: DefaultDevEntry,
		DevToolsDir: toolsDir, DevTestConfigDir: filepath.Join(root, "testcfg"),
	}
	return Builder{Cfg: cfg}, proj, cand
}

func TestBuilderBuildSuccessAndFailurePreserveCandidate(t *testing.T) {
	b, proj, cand := setupBuilderProject(t)
	ctx := context.Background()
	res, err := b.Build(ctx, "")
	if err != nil {
		t.Fatalf("default entry build failed: %v", err)
	}
	bid, _ := res["buildId"].(string)
	if bid == "" || res["deployed"] != false || res["built"] != true || res["entry"] != "src/bundle.ts" {
		t.Fatalf("unexpected build result: %+v", res)
	}
	if bytesN, _ := res["bytes"].(int64); bytesN <= 0 {
		t.Fatalf("bytes = %v", res["bytes"])
	}
	if b1, _ := os.ReadFile(cand); string(b1) == "OLD_CANDIDATE" {
		t.Fatal("candidate was not replaced after successful build")
	}

	// Path traversal, absolute, non-ts, missing, symlink must all fail with INVALID_ARGUMENT.
	linkPath := filepath.Join(proj, "src", "link.ts")
	if err := os.Symlink(filepath.Join(proj, "src", "bundle.ts"), linkPath); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../outside.ts", "/abs/bundle.ts", "src/bundle.js", "src/missing.ts", "src/link.ts", "src/../../x.ts"} {
		_, err := b.Build(ctx, bad)
		ce := &protocol.CodedError{}
		if !asCoded(err, &ce) || ce.Code != "INVALID_ARGUMENT" {
			t.Fatalf("entry %q: expected INVALID_ARGUMENT, got %v", bad, err)
		}
	}

	// TS type error: CONFIG_BUILD_FAILED with structured diagnostics and untouched candidate.
	before, _ := os.ReadFile(cand)
	if err := os.WriteFile(filepath.Join(proj, "src", "bad.ts"), []byte("const x: number = 'not-a-number';\nexport const y = x;\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = b.Build(ctx, "src/bad.ts")
	ce := &protocol.CodedError{}
	if !asCoded(err, &ce) || ce.Code != "CONFIG_BUILD_FAILED" {
		t.Fatalf("expected CONFIG_BUILD_FAILED, got %v", err)
	}
	diags, _ := ce.Data["diagnostics"].([]any)
	if len(diags) == 0 {
		t.Fatalf("missing diagnostics: %+v", ce.Data)
	}
	d0, _ := diags[0].(map[string]any)
	if d0["file"] != "src/bad.ts" || d0["line"] != 1 || d0["stage"] != "typecheck" || d0["code"] == "" || d0["message"] == "" {
		t.Fatalf("unexpected diagnostic shape: %+v", d0)
	}
	if ce.Data["deployed"] != false || ce.Data["candidateUnchanged"] != true {
		t.Fatalf("failure flags wrong: %+v", ce.Data)
	}
	after, _ := os.ReadFile(cand)
	if string(before) != string(after) {
		t.Fatal("failed build modified candidate bundle")
	}
}

func TestBuilderTimeoutAndOutputCap(t *testing.T) {
	b, _, _ := setupBuilderProject(t)
	dir := t.TempDir()
	fakeNode := filepath.Join(dir, "node")
	script := "#!/bin/sh\nprintf '%02000d' 1\nprintf '{\"ok\":false,\"message\":\"no json\"}\\n' >&2\nexit 1\n"
	// Flood stdout beyond cap, keep exit non-zero and non-JSON stdout.
	script = "#!/bin/sh\ni=0; while [ $i -lt 20000 ]; do printf x; i=$((i+1)); done; exit 1\n"
	if err := os.WriteFile(fakeNode, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	b.Cfg.DevNodePath = fakeNode
	_, err := b.Build(context.Background(), "")
	ce := &protocol.CodedError{}
	if !asCoded(err, &ce) || ce.Code != "CONFIG_BUILD_FAILED" {
		t.Fatalf("expected CONFIG_BUILD_FAILED from noisy tool, got %v", err)
	}

	sleepNode := filepath.Join(dir, "sleep-node")
	if err := os.WriteFile(sleepNode, []byte("#!/bin/sh\nsleep 5\n"), 0700); err != nil {
		t.Fatal(err)
	}
	b.Cfg.DevNodePath = sleepNode
	b.Timeout = 300 * time.Millisecond
	start := time.Now()
	_, err = b.Build(context.Background(), "")
	if !asCoded(err, &ce) || ce.Code != "BUILD_TIMEOUT" {
		t.Fatalf("expected BUILD_TIMEOUT, got %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
}

func asCoded(err error, target **protocol.CodedError) bool {
	return errors.As(err, target)
}

func TestComputeVerdictRules(t *testing.T) {
	pass := AttemptResult{Verdict: VerdictPass, Restore: RestoreResult{Passed: true}}
	fail := AttemptResult{Verdict: VerdictFail, Restore: RestoreResult{Passed: true}}
	restoreFail := AttemptResult{Verdict: VerdictPass, Restore: RestoreResult{Passed: false}}
	blocked := AttemptResult{Verdict: VerdictBlocked}
	inc := AttemptResult{Verdict: VerdictInconclusive}

	if v, _, _, _, _ := ComputeVerdict([]AttemptResult{pass, pass}); v != VerdictPass {
		t.Fatalf("all pass got %s", v)
	}
	if v, _, _, _, _ := ComputeVerdict([]AttemptResult{pass, fail, pass}); v != VerdictFail {
		t.Fatalf("one fail must fail whole run, got %s", v)
	}
	if v, _, _, _, _ := ComputeVerdict([]AttemptResult{restoreFail}); v != VerdictFail {
		t.Fatalf("restore failure must fail, got %s", v)
	}
	if v, _, _, _, _ := ComputeVerdict([]AttemptResult{blocked, pass}); v != VerdictBlocked {
		t.Fatalf("blocked precedence got %s", v)
	}
	if v, _, _, _, _ := ComputeVerdict([]AttemptResult{blocked, inc}); v != VerdictInconclusive {
		t.Fatalf("inconclusive precedence got %s", v)
	}
}
