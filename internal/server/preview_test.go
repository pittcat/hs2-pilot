package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/policy"
	"hs2-pilot/internal/protocol"
)

type previewStubRunner struct {
	mu    sync.Mutex
	calls [][]byte
}



func (r *previewStubRunner) Run(ctx context.Context, path string, stdin []byte) (bridge.RunResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, append([]byte(nil), stdin...))
	r.mu.Unlock()
	s := string(stdin)
	idx := strings.Index(s, "JSON.parse(")
	if idx < 0 {
		return bridge.RunResult{ExitCode: 65}, nil
	}
	var lit string
	if err := json.NewDecoder(strings.NewReader(s[idx+len("JSON.parse("):])).Decode(&lit); err != nil {
		return bridge.RunResult{ExitCode: 65}, nil
	}
	var req struct {
		RequestID string `json:"requestId"`
	}
	if err := json.Unmarshal([]byte(lit), &req); err != nil || req.RequestID == "" {
		return bridge.RunResult{ExitCode: 65}, nil
	}
	payload := `{"protocolVersion":1,"requestId":"` + req.RequestID + `","bundleId":"test-bundle","ok":true,"data":{"accepted":true,"state":"idle"}}`
	return bridge.RunResult{Stdout: []byte(payload + "\n"), ExitCode: 0}, nil
}

func (r *previewStubRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *previewStubRunner) lastRequest(t *testing.T) (string, map[string]any) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		t.Fatal("no bridge calls recorded")
	}
	s := string(r.calls[len(r.calls)-1])
	idx := strings.Index(s, "JSON.parse(")
	if idx < 0 {
		t.Fatalf("no JSON.parse in bridge stdin: %s", s)
	}
	var lit string
	if err := json.NewDecoder(strings.NewReader(s[idx+len("JSON.parse("):])).Decode(&lit); err != nil {
		t.Fatalf("decode JSON string literal failed: %v", err)
	}
	var req struct {
		Op   string         `json:"op"`
		Args map[string]any `json:"args"`
	}
	if err := json.Unmarshal([]byte(lit), &req); err != nil {
		t.Fatalf("decode request JSON failed: %v", err)
	}
	return req.Op, req.Args
}

func previewErrCode(err error) string {
	var ce *protocol.CodedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	var be *bridge.CallError
	if errors.As(err, &be) {
		return be.Code
	}
	return ""
}

func TestLayoutPreviewValidationAndSourceTty(t *testing.T) {
	dir := t.TempDir()
	if err := config.EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p := policy.Principal{Name: "layout", Scopes: []string{"layout"}}

	t.Run("previewEnabled=false rejected", func(t *testing.T) {
		cfg := config.Config{Version: 1, LayoutEnabled: true, PreviewEnabled: false}
		b := bridge.New("/bin/true", "var __hs2Pilot={};", "test-bundle")
		sr := &previewStubRunner{}
		b.Runner = sr
		app := NewApp(dir, cfg, b)
		defer app.Close()
		_, err := app.RunTool(ctx, p, "hs2_layout_preview", json.RawMessage(`{"action":"open","uri":"file:///tmp/a.html","sourceTty":"/dev/ttys003"}`))
		if previewErrCode(err) != "PREVIEW_DISABLED" || sr.count() != 0 {
			t.Fatalf("expected PREVIEW_DISABLED with 0 calls, got %v (%d calls)", err, sr.count())
		}
	})

	cfg := config.Config{Version: 1, LayoutEnabled: true, PreviewEnabled: true}
	b := bridge.New("/bin/true", "var __hs2Pilot={};", "test-bundle")
	sr := &previewStubRunner{}
	b.Runner = sr
	app := NewApp(dir, cfg, b)
	defer app.Close()

	badCases := []string{
		`{"action":"open","sourceTty":"/dev/ttys003"}`,
		`{"action":"open","uri":"file:///tmp/a.html"}`,
		`{"action":"open","uri":"file:///tmp/a.html","sourceTty":"/tmp/x"}`,
		`{"action":"open","uri":"file:///tmp/a.html","sourceTty":"/dev/../etc/passwd"}`,
		`{"action":"open","uri":"https://example.com/a.html","sourceTty":"/dev/ttys003"}`,
		`{"action":"status","sourceTty":"/dev/ttys003"}`,
		`{"action":"status","uri":"file:///tmp/a.html"}`,
		`{"action":"exit","sourceTty":"/dev/ttys003"}`,
		`{"action":"exit","uri":"file:///tmp/a.html"}`,
	}
	for _, body := range badCases {
		before := sr.count()
		_, err := app.RunTool(ctx, p, "hs2_layout_preview", json.RawMessage(body))
		if previewErrCode(err) != "INVALID_ARGUMENT" {
			t.Fatalf("body %s: expected INVALID_ARGUMENT, got %v (code=%q)", body, err, previewErrCode(err))
		}
		if sr.count() != before {
			t.Fatalf("body %s: invalid call reached bridge runner (%d -> %d)", body, before, sr.count())
		}
	}

	if _, err := app.RunTool(ctx, p, "hs2_layout_preview", json.RawMessage(`{"action":"open","uri":"file:///tmp/a.html","sourceTty":"/dev/ttys003"}`)); err != nil {
		t.Fatalf("valid open failed: %v", err)
	}
	op, args := sr.lastRequest(t)
	if op != "preview.bridge" || args["action"] != "open" {
		t.Fatalf("unexpected bridge op/args: %s %#v", op, args)
	}
	src, _ := args["source"].(map[string]any)
	if src["tty"] != "/dev/ttys003" || len(src) != 1 {
		t.Fatalf("open bridge args missing source.tty: %#v", args)
	}
	if args["uri"] != "file:///tmp/a.html" {
		t.Fatalf("open bridge args missing uri: %#v", args)
	}

	beforeExit := sr.count()
	if _, err := app.RunTool(ctx, p, "hs2_layout_preview", json.RawMessage(`{"action":"exit"}`)); err != nil {
		t.Fatalf("valid exit failed: %v", err)
	}
	if sr.count() != beforeExit+1 {
		t.Fatal("exit did not call bridge")
	}
	_, exitArgs := sr.lastRequest(t)
	if _, ok := exitArgs["source"]; ok {
		t.Fatalf("exit bridge args must not contain source: %#v", exitArgs)
	}
	if _, ok := exitArgs["uri"]; ok {
		t.Fatalf("exit bridge args must not contain uri: %#v", exitArgs)
	}
	if exitArgs["action"] != "exit" {
		t.Fatalf("exit bridge args action wrong: %#v", exitArgs)
	}

	inspectP := policy.Principal{Name: "inspect", Scopes: []string{"inspect"}}
	if _, err := app.RunTool(ctx, inspectP, "hs2_layout_preview", json.RawMessage(`{"action":"status"}`)); previewErrCode(err) != "FORBIDDEN" {
		t.Fatalf("inspect principal must not call preview tool: %v", err)
	}

	foundSchema := false
	for _, ts := range toolSpecs() {
		if ts.name != "hs2_layout_preview" {
			continue
		}
		foundSchema = true
		props, ok := ts.schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("schema properties missing: %#v", ts.schema)
		}
		if _, ok := props["sourceTty"]; !ok {
			t.Fatalf("schema missing sourceTty: %#v", props)
		}
	}
	if !foundSchema {
		t.Fatal("hs2_layout_preview missing from toolSpecs")
	}
}
