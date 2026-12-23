package server

import (
	"context"
	"encoding/json"
	"testing"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/devcfg"
	"hs2-pilot/internal/policy"
	"hs2-pilot/internal/protocol"
)

type fakeDevBuild struct {
	calls int
}

func (f *fakeDevBuild) Status(ctx context.Context) (map[string]any, error) {
	return map[string]any{"enabled": true}, nil
}
func (f *fakeDevBuild) Reload(ctx context.Context, expectedBuildID string) (map[string]any, error) {
	return map[string]any{"reloaded": true}, nil
}
func (f *fakeDevBuild) Build(ctx context.Context, entry string) (map[string]any, error) {
	f.calls++
	return map[string]any{"built": true, "buildId": "b-server-1", "entry": "src/bundle.ts", "deployed": false}, nil
}
func (f *fakeDevBuild) Diagnostics(ctx context.Context, opts devcfg.DiagnosticsOpts) (map[string]any, error) {
	return map[string]any{"items": []any{}}, nil
}
func (f *fakeDevBuild) Diagnose(ctx context.Context, opts devcfg.DiagnoseOpts) (map[string]any, error) {
	return map[string]any{"verdict": "healthy"}, nil
}
func (f *fakeDevBuild) DebugExport(ctx context.Context, opts devcfg.DebugExportOpts) (map[string]any, error) {
	return map[string]any{"exported": true}, nil
}

func TestDevBuildToolScopeFlagAndStrictArgs(t *testing.T) {
	b := bridge.New("/bin/true", "var __hs2Pilot={};", "test-bundle")
	dev := &fakeDevBuild{}
	cfg := config.Config{DevEnabled: true}
	app := NewApp(t.TempDir(), cfg, b)
	app.Dev = dev
	defer app.Close()

	devP := policy.Principal{Name: "d", Scopes: []string{"dev"}}
	inspectP := policy.Principal{Name: "i", Scopes: []string{"inspect"}}

	// Inspect scope rejected by policy.
	_, err := app.RunTool(context.Background(), inspectP, "hs2_dev_build", json.RawMessage(`{}`))
	if ce, ok := err.(*protocol.CodedError); !ok || ce.Code != "FORBIDDEN" {
		t.Fatalf("expected FORBIDDEN for inspect principal, got %v", err)
	}
	if dev.calls != 0 {
		t.Fatal("build executed despite scope rejection")
	}

	// Unknown field and buildId rejected by strict decode.
	for _, raw := range []string{`{"buildId":"x"}`, `{"out":"/tmp/x"}`, `{"command":"ls"}`, `{"entry":"src/bundle.ts","extra":1}`} {
		_, err = app.RunTool(context.Background(), devP, "hs2_dev_build", json.RawMessage(raw))
		if ce, ok := err.(*protocol.CodedError); !ok || ce.Code != "INVALID_ARGUMENT" {
			t.Fatalf("expected INVALID_ARGUMENT for %s, got %v", raw, err)
		}
	}

	// Valid call passes entry and returns server result.
	out, err := app.RunTool(context.Background(), devP, "hs2_dev_build", json.RawMessage(`{"entry":"src/bundle.ts"}`))
	if err != nil || out["built"] != true || out["deployed"] != false || dev.calls != 1 {
		t.Fatalf("unexpected build outcome: %v %+v", err, out)
	}

	// devEnabled=false rejects with DEV_DISABLED.
	app.Config.DevEnabled = false
	_, err = app.RunTool(context.Background(), devP, "hs2_dev_build", json.RawMessage(`{}`))
	if ce, ok := err.(*protocol.CodedError); !ok || ce.Code != "DEV_DISABLED" {
		t.Fatalf("expected DEV_DISABLED, got %v", err)
	}
}
