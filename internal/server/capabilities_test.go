package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/client"
	"hs2-pilot/internal/config"
)

func TestCapabilitiesAndTemplateResourcesOverMCP(t *testing.T) {
	dir := t.TempDir()
	if err := config.EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := config.CreateToken(dir, "inspect", []string{"inspect"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := config.CreateToken(dir, "dev", []string{"inspect", "dev"}, false); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// devEnabled=false on purpose: hs2_capabilities and template resources must still be readable by inspect scope.
	cfg := config.Config{Version: 1, ListenAddr: ln.Addr().String(), DevEnabled: false}
	b := bridge.New("/bin/true", "var __hs2Pilot={};", "test-bundle")
	app := NewApp(dir, cfg, b)
	app.Dev = nil
	defer app.Close()
	srv := &http.Server{Addr: cfg.ListenAddr, Handler: app.HTTPHandler()}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Shutdown(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	connect := func(cred string) *mcp.ClientSession {
		tok, _ := config.ReadTokenFile(config.TokenFilePath(dir, cred))
		cl := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		cs, err := cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: cfg.URL(), HTTPClient: client.HTTPClient(tok)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return cs
	}

	inspectCS := connect("inspect")
	defer inspectCS.Close()

	tools, err := inspectCS.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	seenCap := false
	for _, tool := range tools.Tools {
		if tool.Name == "hs2_capabilities" {
			seenCap = true
		}
		if tool.Name == "hs2_dev_scaffold" {
			t.Fatal("dev scaffold tool listed for inspect-only principal")
		}
	}
	if !seenCap {
		t.Fatal("hs2_capabilities missing from tools/list for inspect principal")
	}

	res, err := inspectCS.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_capabilities", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("hs2_capabilities failed without devEnabled: err=%v res=%+v", err, res)
	}
	sc := res.StructuredContent.(map[string]any)
	if sc["bundleId"] != "test-bundle" || sc["diagnostics"].(map[string]any)["unhandledAsyncErrors"] != "unavailable" {
		t.Fatalf("unexpected capabilities payload: %+v", sc)
	}
	// Strict args: extra field rejected.
	badRes, err := inspectCS.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_capabilities", Arguments: map[string]any{"dir": "/tmp"}})
	if err != nil || !badRes.IsError {
		t.Fatal("hs2_capabilities must reject unknown arguments")
	}

	// Resources list and read all five templates.
	rlist, err := inspectCS.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	uris := map[string]bool{}
	for _, r := range rlist.Resources {
		uris[r.URI] = true
	}
	expected := []string{
		"hs2://templates/hotkey-focus", "hs2://templates/split-layout", "hs2://templates/application-watcher",
		"hs2://templates/window-watcher", "hs2://templates/timer",
	}
	for _, u := range expected {
		if !uris[u] {
			t.Fatalf("template resource %s not listed: %v", u, uris)
		}
		rr, err := inspectCS.ReadResource(ctx, &mcp.ReadResourceParams{URI: u})
		if err != nil || len(rr.Contents) != 1 {
			t.Fatalf("read resource %s failed: %v", u, err)
		}
		c0 := rr.Contents[0]
		if c0.MIMEType != "application/json" {
			t.Fatalf("unexpected MIME type: %s", c0.MIMEType)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(c0.Text), &m); err != nil || m["code"] == "" || m["purpose"] == "" || m["cleanup"] == "" || m["verify"] == nil {
			t.Fatalf("resource text not full template JSON: %s err=%v", c0.Text[:120], err)
		}
	}

	// dev scaffold tool over MCP: dev scope works, inspect scope rejected; overwrite refused.
	devCS := connect("dev")
	defer devCS.Close()
	projDir := t.TempDir()
	app.Config.DevProjectDir = projDir
	// app.Config is read in runToolInner by value reference on App, so updating app.Config updates handler behavior.
	r1, err := devCS.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_dev_scaffold", Arguments: map[string]any{"template": "timer", "target": "src/t1.ts"}})
	if err != nil {
		t.Fatal(err)
	}
	// DevEnabled was false initially, so expect DEV_DISABLED until toggled.
	if !r1.IsError {
		t.Fatal("expected dev scaffold to be rejected while devEnabled=false")
	}
	app.Config.DevEnabled = true
	r2, err := devCS.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_dev_scaffold", Arguments: map[string]any{"template": "timer", "target": "src/t1.ts"}})
	if err != nil || r2.IsError {
		t.Fatalf("dev scaffold failed with devEnabled=true: %v %+v", err, r2)
	}
	r3, err := devCS.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_dev_scaffold", Arguments: map[string]any{"template": "timer", "target": "src/t1.ts"}})
	if err != nil || !r3.IsError {
		t.Fatal("scaffold overwrite must fail via MCP")
	}
	// Note: serverFor caches per principal/scope set and closures call App.RunTool on shared app — Config mutation visible.
}
