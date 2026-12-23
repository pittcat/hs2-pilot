package bridge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseOutputAdversarial(t *testing.T) {
	rid := "req-1"
	bid := "bundle-a"
	good := `{"protocolVersion":1,"requestId":"req-1","bundleId":"bundle-a","ok":true,"data":{"n":42}}`
	cases := []struct {
		name    string
		stdout  string
		exit    int
		wantErr string
	}{
		{"clean", good + "\n", 0, ""},
		{"unrelated_logs", "some log line\n[info] hello\n" + good + "\nother\n", 0, ""},
		{"non_envelope_json_ignored", `{"msg":"log"}` + "\n" + good + "\n", 0, ""},
		{"wrong_id_only", strings.ReplaceAll(good, "req-1", "req-other") + "\n", 0, "PROTOCOL_ERROR"},
		{"good_plus_wrong_id", good + "\n" + strings.ReplaceAll(good, "req-1", "req-other") + "\n", 0, "PROTOCOL_ERROR"},
		{"duplicate", good + "\n" + good + "\n", 0, "PROTOCOL_ERROR"},
		{"truncated", `{"protocolVersion":1,"requestId":"req-1",` + "\n", 0, "PROTOCOL_ERROR"},
		{"empty", "log only\n", 0, "PROTOCOL_ERROR"},
		{"bundle_mismatch", strings.ReplaceAll(good, "bundle-a", "bundle-b") + "\n", 0, "BUNDLE_MISMATCH"},
		{"js_exception_exit65", "\x1b[91mError: boom\x1b[0m\n", 65, "JS_EXCEPTION"},
		{"ipc_exit1", "Error: Hammerspoon 2 is not connected to the IPC broker.\n", 1, "IPC_UNAVAILABLE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := ParseOutput([]byte(tc.stdout), tc.exit, "", rid, bid)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected err: %v", err)
				}
				m := data.(map[string]any)
				if m["n"].(float64) != 42 {
					t.Fatal("bad data")
				}
				return
			}
			var ce *CallError
			if !errors.As(err, &ce) || ce.Code != tc.wantErr {
				t.Fatalf("wanted %s, got %v", tc.wantErr, err)
			}
		})
	}
}

type blockingRunner struct{ started chan struct{} }

func (r blockingRunner) Run(ctx context.Context, path string, stdin []byte) (RunResult, error) {
	select {
	case r.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return RunResult{}, ctx.Err()
}

func TestWriteTimeoutMarksOutcomeUnknown(t *testing.T) {
	b := New("/nonexistent/hs2", "var x=1", "b")
	br := blockingRunner{started: make(chan struct{})}
	b.Runner = br
	b.WriteTimeout = 30 * time.Millisecond
	_, err := b.Call(context.Background(), "windows.applyFrames", map[string]any{"moves": []any{map[string]any{"id": 1, "target": map[string]any{"x": 0.0, "y": 0.0, "w": 10.0, "h": 10.0}}}})
	var ce *CallError
	if !errors.As(err, &ce) || ce.Code != "TIMEOUT" || !ce.OutcomeUnknown {
		t.Fatalf("expected TIMEOUT OutcomeUnknown, got %v", err)
	}
}

func TestBuildExpressionSingleLineSafeLiteral(t *testing.T) {
	b := New("/x", "var __hs2Pilot={run:function(x){return JSON.stringify(x)}}", "bid")
	raw := `{"protocolVersion":1,"requestId":"r","op":"probe","args":{"echo":"\"\\\n\u2028\u2029 </script>"}}`
	expr := b.BuildExpression([]byte(raw))
	if strings.Count(expr, "\n") != 1 || !strings.HasSuffix(expr, "\n") {
		t.Fatalf("expression has embedded newline: %q", expr)
	}
	if strings.Contains(expr, "\u2028") || strings.Contains(expr, "\u2029") {
		t.Fatal("literal U+2028/2029 not escaped")
	}
}
