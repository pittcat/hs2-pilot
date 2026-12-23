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
func (f *fakeDevBuild) Inventory(ctx context.Context) (map[string]any, error) {
	return map[string]any{"available": true, "coverage": "instrumented resources only"}, nil
}
func (f *fakeDevBuild) Events(ctx context.Context, opts devcfg.EventOpts) (map[string]any, error) {
	return map[string]any{"available": true, "items": []any{}}, nil
}
func (f *fakeDevBuild) Versions(ctx context.Context) (map[string]any, error) {
	return map[string]any{"items": []any{}, "capacity": 5}, nil
}
func (f *fakeDevBuild) Rollback(ctx context.Context, buildID string) (map[string]any, error) {
	return map[string]any{"rolledBack": true, "buildId": buildID}, nil
}
func (f *fakeDevBuild) Test(ctx context.Context, opts devcfg.TestOpts) (map[string]any, error) {
	return map[string]any{"verdict": "pass", "scenario": opts.Scenario}, nil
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

func TestDevToolsScopeAndFlagGates(t *testing.T) {
	b := bridge.New("/bin/true", "var __hs2Pilot={};", "test-bundle")
	dev := &fakeDevBuild{}
	app := NewApp(t.TempDir(), config.Config{DevEnabled: true}, b)
	app.Dev = dev
	defer app.Close()

	devP := policy.Principal{Name: "d", Scopes: []string{"dev"}}
	inspectP := policy.Principal{Name: "i", Scopes: []string{"inspect"}}

	for _, tool := range []string{"hs2_dev_build", "hs2_diagnostics_tail", "hs2_dev_diagnose", "hs2_dev_debug_export", "hs2_runtime_inventory", "hs2_event_tail", "hs2_dev_versions", "hs2_dev_rollback", "hs2_dev_scaffold", "hs2_dev_test"} {
		_, err := app.RunTool(context.Background(), inspectP, tool, json.RawMessage(`{}`))
		if ce, ok := err.(*protocol.CodedError); !ok || ce.Code != "FORBIDDEN" {
			t.Fatalf("%s: expected FORBIDDEN for inspect principal, got %v", tool, err)
		}
		app.Config.DevEnabled = false
		_, err = app.RunTool(context.Background(), devP, tool, json.RawMessage(`{}`))
		if ce, ok := err.(*protocol.CodedError); !ok || ce.Code != "DEV_DISABLED" {
			t.Fatalf("%s: expected DEV_DISABLED, got %v", tool, err)
		}
		app.Config.DevEnabled = true
	}

	// Strict arg / read-only checks.
	if _, err := app.RunTool(context.Background(), devP, "hs2_runtime_inventory", json.RawMessage(`{"limit":5}`)); err == nil {
		t.Fatal("inventory must reject fields")
	}
	if !isReadOnlyTool("hs2_runtime_inventory") || !isReadOnlyTool("hs2_event_tail") || !isReadOnlyTool("hs2_dev_diagnose") {
		t.Fatal("inventory/events/diagnose must be annotated read-only")
	}
	if isReadOnlyTool("hs2_dev_debug_export") || isReadOnlyTool("hs2_dev_build") {
		t.Fatal("debug_export and build write files and must not be annotated read-only")
	}
}

func TestDevTestToolArgsScopeAndFlag(t *testing.T) {
	b := bridge.New("/bin/true", "var __hs2Pilot={};", "test-bundle")
	dev := &fakeDevBuild{}
	app := NewApp(t.TempDir(), config.Config{DevEnabled: true}, b)
	app.Dev = dev
	defer app.Close()

	inspectP := policy.Principal{Name: "i", Scopes: []string{"inspect"}}
	devP := policy.Principal{Name: "d", Scopes: []string{"dev", "layout"}}
	if _, err := app.RunTool(context.Background(), inspectP, "hs2_dev_test", json.RawMessage(`{}`)); err == nil {
		t.Fatal("inspect principal must not run dev test")
	}
	for _, raw := range []string{
		`{"repeat":11}`, `{"repeat":-1}`, `{"suite":"bogus"}`, `{"triggerSource":"teleport"}`, `{"script":"evil()"}`, `{"cmd":"ls"}`,
	} {
		if _, err := app.RunTool(context.Background(), devP, "hs2_dev_test", json.RawMessage(raw)); err == nil {
			t.Fatalf("expected rejection for %s", raw)
		}
	}
	if isReadOnlyTool("hs2_dev_test") || isReadOnlyTool("hs2_dev_scaffold") || isReadOnlyTool("hs2_dev_rollback") {
		t.Fatal("test/scaffold/rollback must not be read-only annotated")
	}
}
