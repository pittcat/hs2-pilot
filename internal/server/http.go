package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/devcfg"
	"hs2-pilot/internal/policy"
	"hs2-pilot/internal/protocol"
)

type principalContextKey struct{}

func principalFromContext(ctx context.Context) (policy.Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(policy.Principal)
	return p, ok
}

type toolSpec struct {
	name        string
	description string
	schema      map[string]any
}

func objSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	m := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func toolSpecs() []toolSpec {
	intSchema := map[string]any{"type": "integer"}
	return []toolSpec{
		{"hs2_health", "Report service, hs2 IPC, permission and capability diagnostics (works when hs2 is unavailable).", objSchema(nil)},
		{"hs2_window_list", "List standard windows by ID, pid, app, frame, screen and state. Titles require titles scope.", objSchema(map[string]any{"pid": intSchema, "includeTitle": map[string]any{"type": "boolean"}})},
		{"hs2_window_focused", "Return the currently focused window or an explicit focused=false result.", objSchema(nil)},
		{"hs2_screen_list", "List screens with full/usable frames and coordinate unit.", objSchema(nil)},
		{"hs2_layout_save", "Save 1 or 2 window frames/focus in a 24h private snapshot; pass snapshotId to append the second window.", objSchema(map[string]any{
			"windowIds":  map[string]any{"type": "array", "items": intSchema, "minItems": 1, "maxItems": 2},
			"snapshotId": map[string]any{"type": "string"},
		}, "windowIds")},
		{"hs2_layout_split", "Split two snapshot-matched windows into ratio halves on the left window's usable screen.", objSchema(map[string]any{
			"leftId": intSchema, "rightId": intSchema, "ratio": map[string]any{"type": "number", "minimum": 0.3, "maximum": 0.7},
			"snapshotId": map[string]any{"type": "string"},
		}, "leftId", "rightId", "snapshotId")},
		{"hs2_layout_restore", "Restore a saved layout (idempotent). Use dryRun=true to inspect differences first.", objSchema(map[string]any{
			"snapshotId": map[string]any{"type": "string"}, "dryRun": map[string]any{"type": "boolean"},
		}, "snapshotId")},
		{"hs2_layout_preview", "Invoke the allowlisted local Chrome preview bridge (status/open/exit) when previewEnabled=true. open requires uri and sourceTty of the initiating local PTY.", objSchema(map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"status", "open", "exit"}}, "uri": map[string]any{"type": "string"}, "sourceTty": map[string]any{"type": "string"},
		}, "action")},
		{"hs2_api_search", "Search the local hammerspoon.d.ts API index offline.", objSchema(map[string]any{
			"query": map[string]any{"type": "string"}, "limit": intSchema,
		}, "query")},
		{"hs2_api_inspect", "Inspect one exact local API symbol (or list candidates when ambiguous).", objSchema(map[string]any{
			"symbol": map[string]any{"type": "string"},
		}, "symbol")},
		{"hs2_config_status", "Report development test config status and IPC reachability.", objSchema(nil)},
		{"hs2_config_reload", "Reload the prebuilt candidate test bundle with expectedBuildId and roll back on failure.", objSchema(map[string]any{
			"expectedBuildId": map[string]any{"type": "string"},
		}, "expectedBuildId")},
		{"hs2_dev_build", "Build the isolated dev project TypeScript entry into the fixed candidate bundle using the fixed server-side tool. Does not deploy or reload; returns structured diagnostics and a server-generated buildId.", objSchema(map[string]any{
			"entry": map[string]any{"type": "string"},
		})},
		{"hs2_diagnostics_tail", "Read incremental cursor-based, filtered and redacted diagnostic events from the test config (levels: debug/info/warn/error, stages, buildId). Cursor reset:true on runtime change; dropped reports ring buffer overflow.", objSchema(map[string]any{
			"after": map[string]any{"type": "string"}, "limit": intSchema,
			"levels":  map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"debug", "info", "warn", "error"}}},
			"stages":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"buildId": map[string]any{"type": "string"},
		})},
		{"hs2_dev_diagnose", "Read-only evidence-based fault localization across build, deploy, init, IPC, permission, registration, trigger, callback and action stages. Never replays writes or reproduces faults. Verdict healthy/failed/degraded/inconclusive.", objSchema(map[string]any{
			"traceId": map[string]any{"type": "string"}, "buildId": map[string]any{"type": "string"},
			"compareToBuildId": map[string]any{"type": "string"},
			"includeEvents":    map[string]any{"type": "boolean"}, "includeState": map[string]any{"type": "boolean"},
		})},
		{"hs2_dev_debug_export", "Export a redacted, hash-manifested diagnostic evidence bundle to fixed private diagnostics/<runId>/ (max 1 MiB, 20 bundles / 7 days retention). Accepts traceId or runId, never a directory path.", objSchema(map[string]any{
			"traceId": map[string]any{"type": "string"}, "runId": map[string]any{"type": "string"},
		})},
		{"hs2_runtime_inventory", "List SDK-registered controlled hotkey, watcher and timer resources with trigger counts. Coverage is instrumented SDK-registered resources only (not arbitrary unregistered HS2 objects).", objSchema(nil)},
		{"hs2_event_tail", "Read incremental cursor-paginated semantic business events (type, name, data, source direct/physical). Uses runtimeId:seq cursors with reset:true on reload and dropped on ring overflow.", objSchema(map[string]any{
			"after": map[string]any{"type": "string"}, "limit": intSchema,
			"types": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		})},
		{"hs2_dev_versions", "List verified build versions (verified by reload with new runtimeId, matching buildId, ready and real window query). Capacity 5; unverified/failed builds are never listed.", objSchema(nil)},
		{"hs2_dev_rollback", "Transactionally roll back to a verified buildId from the version store, verifying new runtimeId, target buildId, ready and window query. Restores pre-rollback version on failure. Write operation; on unknown timeout read status first, never blind-retry.", objSchema(map[string]any{
			"buildId": map[string]any{"type": "string"},
		}, "buildId")},
		{"hs2_capabilities", "Report HS2 version, embedded runtime bundleId, declaration/index version and staleness, dev configuration, fixed build tool availability, feature flags, verified templates and diagnostic capability limits. Requires inspect scope only (no devEnabled needed).", objSchema(nil)},
		{"hs2_dev_scaffold", "Create a new TypeScript file from a named template inside devProjectDir. Never overwrites existing files and rejects path traversal and symlinks. Requires devEnabled=true.", objSchema(map[string]any{
			"template": map[string]any{"type": "string"}, "target": map[string]any{"type": "string"},
		}, "template", "target")},
		{"hs2_dev_test", "Run fixed script development test scenarios with lifecycle, standard assertions, readback, restore and verdict (pass/fail/blocked/inconclusive). suite=unit runs pure Node node:test in fixed <devProjectDir>/test without touching live HS2; suite=integration runs allowlisted scenarios only (never caller code). CLI exits 0 only on pass (except --list).", objSchema(map[string]any{
			"suite":    map[string]any{"type": "string", "enum": []string{"unit", "integration"}},
			"scenario": map[string]any{"type": "string"}, "repeat": map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
			"stopOnFailure": map[string]any{"type": "boolean"}, "traceId": map[string]any{"type": "string"},
			"list": map[string]any{"type": "boolean"}, "triggerSource": map[string]any{"type": "string", "enum": []string{"direct", "physical"}},
		})},
		{"hs2_notify_history", "Query local Agent notification history (works without notification permission).", objSchema(map[string]any{
			"limit": intSchema,
		})},
		{"hs2_notify_test", "Send a test Agent notification through the resident notify module.", objSchema(map[string]any{
			"title": map[string]any{"type": "string"}, "body": map[string]any{"type": "string"}, "eventId": map[string]any{"type": "string"},
		}, "title")},
	}
}

func isReadOnlyTool(name string) bool {
	switch name {
	case "hs2_health", "hs2_window_list", "hs2_window_focused", "hs2_screen_list", "hs2_api_search", "hs2_api_inspect", "hs2_config_status", "hs2_diagnostics_tail", "hs2_dev_diagnose", "hs2_runtime_inventory", "hs2_event_tail", "hs2_dev_versions", "hs2_capabilities", "hs2_notify_history":
		return true
	}
	return false
}

func (a *App) serverFor(p policy.Principal) *mcp.Server {
	a.serversMu.Lock()
	defer a.serversMu.Unlock()
	key := p.Name + ":" + strings.Join(p.Scopes, ",")
	if s, ok := a.servers[key]; ok {
		return s
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "hs2-pilot", Version: AppVersion}, &mcp.ServerOptions{
		Instructions: "macOS Hammerspoon 2 pilot. Check hs2_health first. Select windows by numeric ID, never by title. Use layout restore --dry-run (or dryRun=true) before restore. Never blind-retry unknown write outcomes.",
	})
	specs := toolSpecs()
	sort.Slice(specs, func(i, j int) bool { return specs[i].name < specs[j].name })
	for _, ts := range specs {
		if !policy.CanCall(p, ts.name) {
			continue
		}
		toolName := ts.name
		var ann *mcp.ToolAnnotations
		if isReadOnlyTool(toolName) {
			f := false
			ann = &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &f, IdempotentHint: true, OpenWorldHint: &f}
		} else {
			t := true
			ann = &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &t, OpenWorldHint: &t}
		}
		s.AddTool(&mcp.Tool{Name: ts.name, Description: ts.description, InputSchema: ts.schema, Annotations: ann}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			reqID := "mcp_" + randHex(8)
			var args json.RawMessage
			if req != nil && req.Params != nil {
				args = req.Params.Arguments
			}
			ctx = devcfg.WithRequestID(ctx, reqID)
			data, err := a.RunTool(ctx, p, toolName, args)
			return makeToolResult(data, err, reqID), nil
		})
	}
	for _, name := range devcfg.TemplateNames() {
		tplName := name
		uri := "hs2://templates/" + tplName
		full, err := devcfg.TemplateByNameForConfig(a.Config, tplName)
		if err != nil {
			continue
		}
		desc, _ := full["purpose"].(string)
		s.AddResource(&mcp.Resource{URI: uri, Name: tplName, Description: desc, MIMEType: "application/json"}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			full, err := devcfg.TemplateByNameForConfig(a.Config, tplName)
			if err != nil {
				return nil, mcp.ResourceNotFoundError(uri)
			}
			b, _ := json.Marshal(full)
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "application/json", Text: string(b)}}}, nil
		})
	}
	a.servers[key] = s
	return s
}

func makeToolResult(data map[string]any, err error, reqID string) *mcp.CallToolResult {
	if err == nil {
		if data == nil {
			data = map[string]any{}
		}
		if _, ok := data["requestId"]; !ok {
			data["requestId"] = reqID
		}
		if _, ok := data["ok"]; !ok {
			data["ok"] = true
		}
		summary, _ := json.Marshal(map[string]any{"ok": true, "requestId": reqID})
		return &mcp.CallToolResult{StructuredContent: data, Content: []mcp.Content{&mcp.TextContent{Text: string(summary)}}}
	}
	payload := map[string]any{"ok": false, "requestId": reqID}
	var ce *protocol.CodedError
	var be *bridge.CallError
	switch {
	case errors.As(err, &ce):
		payload["code"] = ce.Code
		payload["message"] = ce.Message
		if ce.Recovery != "" {
			payload["recovery"] = ce.Recovery
		}
		if ce.Data != nil {
			payload["details"] = ce.Data
			if ou, ok := ce.Data["outcomeUnknown"].(bool); ok && ou {
				payload["outcomeUnknown"] = true
			}
		}
	case errors.As(err, &be):
		payload["code"] = be.Code
		payload["message"] = be.Message
		if be.Recovery != "" {
			payload["recovery"] = be.Recovery
		}
		if be.OutcomeUnknown {
			payload["outcomeUnknown"] = true
		}
	case errors.Is(err, context.Canceled):
		payload["code"] = "CANCELED"
		payload["message"] = "request canceled"
	default:
		payload["code"] = "INTERNAL_ERROR"
		payload["message"] = err.Error()
	}
	text, _ := json.Marshal(payload)
	return &mcp.CallToolResult{IsError: true, StructuredContent: payload, Content: []mcp.Content{&mcp.TextContent{Text: string(text)}}}
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (a *App) securityMiddleware(next http.Handler, requireAuth bool, requiredScope string) http.Handler {
	_, port, _ := net.SplitHostPort(a.Config.ListenAddr)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := url.Parse("http://" + r.Host)
		if err != nil || u.Hostname() != "127.0.0.1" || (u.Port() != "" && u.Port() != port) || (u.Port() == "" && port != "80") {
			writeHTTPError(w, http.StatusForbidden, "untrusted Host header")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !a.trustedOrigin(origin, port) {
			writeHTTPError(w, http.StatusForbidden, "untrusted Origin")
			return
		}
		if requireAuth {
			h := r.Header.Get("Authorization")
			if !strings.HasPrefix(h, "Bearer ") {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeHTTPError(w, http.StatusUnauthorized, "bearer token required")
				return
			}
			tok := strings.TrimPrefix(h, "Bearer ")
			p, ok := config.ResolvePrincipal(a.Dir, tok)
			if !ok {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeHTTPError(w, http.StatusUnauthorized, "invalid bearer token")
				return
			}
			if requiredScope != "" && !p.Has(requiredScope) {
				writeHTTPError(w, http.StatusForbidden, "credential lacks required scope")
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), principalContextKey{}, p))
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) trustedOrigin(origin, port string) bool {
	for _, t := range a.Config.TrustedOrigins {
		if origin == t {
			return true
		}
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
		return false
	}
	if u.Port() != "" && u.Port() != port {
		return false
	}
	return u.Port() != "" || port == "80" || port == "443"
}

func writeHTTPError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}

func (a *App) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/healthz", a.securityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "service": "hs2-pilot", "version": AppVersion})
	}), false, ""))

	streamable := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		p, _ := principalFromContext(r.Context())
		return a.serverFor(p)
	}, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		MaxRequestBodyBytes:          256 * 1024,
		PropagateRequestCancellation: true,
	})
	mux.Handle("/mcp", a.securityMiddleware(streamable, true, ""))
	if a.EventHandler != nil {
		mux.Handle("/v1/events", a.securityMiddleware(a.EventHandler, true, policy.ScopeNotify))
	}
	if a.ClickHandler != nil {
		mux.Handle("/v1/notify/clicked", a.securityMiddleware(a.ClickHandler, false, ""))
	}
	return mux
}

func (a *App) HTTPServer() *http.Server {
	return &http.Server{
		Addr:              a.Config.ListenAddr,
		Handler:           a.HTTPHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		WriteTimeout:      10 * time.Minute,
		MaxHeaderBytes:    16 * 1024,
	}
}
