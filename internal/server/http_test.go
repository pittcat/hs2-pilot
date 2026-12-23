package server

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/client"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/layout"
	"hs2-pilot/internal/protocol"
)

type bridgeStubRunner struct {
	writeCalls atomic.Int32
}

var ridRe = regexp.MustCompile(`"requestId":"(r_[0-9a-f]+)"`)

func (r *bridgeStubRunner) Run(ctx context.Context, path string, stdin []byte) (bridge.RunResult, error) {
	m := ridRe.FindSubmatch(stdin)
	if m == nil {
		return bridge.RunResult{ExitCode: 65}, nil
	}
	rid := string(m[1])
	if bytes.Contains(stdin, []byte(`"windows.applyFrames"`)) || bytes.Contains(stdin, []byte(`"window.focus"`)) {
		r.writeCalls.Add(1)
	}
	payload := `{"protocolVersion":1,"requestId":"` + rid + `","bundleId":"test-bundle","ok":true,"data":{"windows":[],"results":[],"status":{"runtimeId":"rt","ready":true}}}`
	if bytes.Contains(stdin, []byte(`"window.list"`)) || bytes.Contains(stdin, []byte(`"screen.list"`)) {
		payload = `{"protocolVersion":1,"requestId":"` + rid + `","bundleId":"test-bundle","ok":true,"data":[]}`
	}
	return bridge.RunResult{Stdout: []byte(payload + "\n"), ExitCode: 0}, nil
}

func TestHTTPAuthOriginHostAndScopeBoundaries(t *testing.T) {
	dir := t.TempDir()
	if err := config.EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []struct {
		name   string
		scopes []string
	}{{"inspect", []string{"inspect"}}, {"layout", []string{"inspect", "layout"}}, {"other", []string{"inspect"}}} {
		if _, err := config.CreateToken(dir, spec.name, spec.scopes, false); err != nil {
			t.Fatal(err)
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Version: 1, ListenAddr: ln.Addr().String(), LayoutEnabled: false}
	b := bridge.New("/bin/true", "var __hs2Pilot={};", "test-bundle")
	sr := &bridgeStubRunner{}
	b.Runner = sr
	app := NewApp(dir, cfg, b)
	defer app.Close()
	srv := &http.Server{Addr: cfg.ListenAddr, Handler: app.HTTPHandler()}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Shutdown(context.Background())

	inspectTok, _ := config.ReadTokenFile(config.TokenFilePath(dir, "inspect"))
	layoutTok, _ := config.ReadTokenFile(config.TokenFilePath(dir, "layout"))

	// Raw POST checks.
	initBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	rawReq := func(token, host, origin string) int {
		req, _ := http.NewRequest(http.MethodPost, "http://"+cfg.ListenAddr+"/mcp", bytes.NewReader(initBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := rawReq("", "", ""); got != http.StatusUnauthorized {
		t.Fatalf("no token status = %d", got)
	}
	if got := rawReq("forged-token-000000000000000000000000000000", "", ""); got != http.StatusUnauthorized {
		t.Fatalf("forged token status = %d", got)
	}
	if got := rawReq(inspectTok, "evil.example.com", ""); got != http.StatusForbidden {
		t.Fatalf("evil Host status = %d", got)
	}
	if got := rawReq(inspectTok, "", "https://evil.example.com"); got != http.StatusForbidden {
		t.Fatalf("evil Origin status = %d", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Inspect credential: layout tools hidden from tools/list, direct call fails without window writes.
	cl := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: cfg.URL(), HTTPClient: client.HTTPClient(inspectTok)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name == "hs2_layout_split" {
			t.Fatal("layout tool listed for inspect token")
		}
	}
	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_layout_split", Arguments: map[string]any{"leftId": 1, "rightId": 2, "snapshotId": "snp_12345678"}}); err == nil {
		// If SDK returns tool-not-found in result IsError rather than Go error, check below.
	}
	res, callErr := cs.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_layout_split", Arguments: map[string]any{"leftId": 1, "rightId": 2, "snapshotId": "snp_12345678"}})
	if callErr == nil && (res == nil || !res.IsError) {
		t.Fatalf("direct hidden tool call unexpectedly succeeded: %v %v", res, callErr)
	}
	_ = cs.Close()
	if sr.writeCalls.Load() != 0 {
		t.Fatalf("inspect token caused writes: %d", sr.writeCalls.Load())
	}

	// Layout scope but layoutEnabled=false -> LAYOUT_DISABLED isError and no writes.
	lres, err := client.CallTool(ctx, cfg, layoutTok, "hs2_layout_split", map[string]any{"leftId": 1, "rightId": 2, "snapshotId": "snp_12345678"})
	_ = lres
	ce := &protocol.CodedError{}
	if err == nil || !asCoded(err, &ce) || ce.Code != "LAYOUT_DISABLED" {
		t.Fatalf("expected LAYOUT_DISABLED, got %v", err)
	}
	if sr.writeCalls.Load() != 0 {
		t.Fatal("disabled layout caused window writes")
	}

	// Cross-identity restore fails even with a valid snapshot ID owned by another principal.
	lm := app.Layout
	snap := &layout.Snapshot{Version: 1, ID: "snp_abcdef1234567890", Principal: "layout", CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour), Status: "saved"}
	if err := lm.Store.Save(snap); err != nil {
		t.Fatal(err)
	}
	app.Config.LayoutEnabled = true
	cerr := otherCrossCheck(t, ctx, cfg, dir)
	ce = &protocol.CodedError{}
	if !asCoded(cerr, &ce) || ce.Code != "SNAPSHOT_NOT_FOUND" {
		t.Fatalf("cross identity restore got wrong error: %v", cerr)
	}
}

func otherCrossCheck(t *testing.T, ctx context.Context, cfg config.Config, dir string) error {
	t.Helper()
	_, _ = config.CreateToken(dir, "otherlayout", []string{"inspect", "layout"}, false)
	tok2, err := config.ReadTokenFile(config.TokenFilePath(dir, "otherlayout"))
	if err != nil {
		t.Fatal(err)
	}
	_, cerr := client.CallTool(ctx, cfg, tok2, "hs2_layout_restore", map[string]any{"snapshotId": "snp_abcdef1234567890"})
	if cerr == nil {
		t.Fatal("cross identity restore unexpectedly succeeded")
	}
	return cerr
}

func asCoded(err error, target **protocol.CodedError) bool {
	var c *protocol.CodedError
	if errors.As(err, &c) {
		*target = c
		return true
	}
	return false
}
