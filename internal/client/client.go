package client

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

type bearerTransport struct {
	base  http.RoundTripper
	token string
}

func (t bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(clone)
}

func HTTPClient(token string) *http.Client {
	tr := &http.Transport{Proxy: nil, MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second}
	return &http.Client{
		Timeout:   40 * time.Second,
		Transport: bearerTransport{base: tr, token: token},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func CallTool(ctx context.Context, cfg config.Config, token, tool string, args map[string]any) (map[string]any, error) {
	if args == nil {
		args = map[string]any{}
	}
	cctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	hc := HTTPClient(token)
	cl := mcp.NewClient(&mcp.Implementation{Name: "hs2-pilot-cli", Version: "1"}, nil)
	transport := &mcp.StreamableClientTransport{Endpoint: cfg.URL(), HTTPClient: hc, MaxRetries: 0}
	cs, err := cl.Connect(cctx, transport, nil)
	if err != nil {
		return nil, classifyConnectError(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(cctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return nil, protocol.E("MCP_PROTOCOL_ERROR", sanitizeErr(err), "check service status and run hs2-pilot doctor --json")
	}
	return extractResult(res)
}

func classifyConnectError(err error) error {
	msg := sanitizeErr(err)
	if strings.Contains(msg, "401") || strings.Contains(strings.ToLower(msg), "unauthorized") {
		return protocol.E("AUTH_FAILED", "MCP endpoint rejected bearer token (401)", "check --token-file or HS2_PILOT_TOKEN_FILE; never pass tokens on the command line")
	}
	if strings.Contains(msg, "403") {
		return protocol.E("ACCESS_DENIED", "MCP HTTP request rejected (403): check Host/Origin or scope", "")
	}
	if strings.Contains(msg, "connection refused") || strings.Contains(msg, "dial tcp") {
		return protocol.E("SERVICE_OFFLINE", "cannot reach local hs2-pilot service: "+msg, "run hs2-pilot service install or hs2-pilot service start")
	}
	return protocol.E("MCP_CONNECT_ERROR", msg, "run hs2-pilot doctor --json")
}

func sanitizeErr(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	r := []rune(s)
	if len(r) > 300 {
		return string(r[:300])
	}
	return s
}

func extractResult(res *mcp.CallToolResult) (map[string]any, error) {
	if res == nil {
		return nil, protocol.E("MCP_PROTOCOL_ERROR", "empty tool result", "")
	}
	m, _ := res.StructuredContent.(map[string]any)
	if m == nil {
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				var parsed map[string]any
				if json.Unmarshal([]byte(tc.Text), &parsed) == nil && parsed != nil {
					m = parsed
					break
				}
			}
		}
	}
	if !res.IsError {
		if m == nil {
			m = map[string]any{}
		}
		return m, nil
	}
	if m == nil {
		m = map[string]any{}
	}
	code, _ := m["code"].(string)
	if code == "" {
		code = "TOOL_ERROR"
	}
	msg, _ := m["message"].(string)
	if msg == "" {
		msg = "tool call failed"
	}
	rec, _ := m["recovery"].(string)
	ce := protocol.E(code, msg, rec)
	if det, ok := m["details"].(map[string]any); ok {
		ce.Data = det
	}
	return nil, ce
}

