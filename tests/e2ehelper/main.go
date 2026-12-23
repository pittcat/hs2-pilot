package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hs2-pilot/internal/client"
	"hs2-pilot/internal/config"
)

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1)*p + 0.5)
	return sorted[idx]
}

func connect(ctx context.Context, url, token string) (*mcp.ClientSession, error) {
	cl := mcp.NewClient(&mcp.Implementation{Name: "hs2-pilot-e2e-helper", Version: "1"}, nil)
	hc := client.HTTPClient(token)
	hc.Timeout = 30 * time.Second
	tr := &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: hc, MaxRetries: 0}
	return cl.Connect(ctx, tr, nil)
}

func main() {
	mode := flag.String("mode", "mcpcheck", "mcpcheck|memload|call")
	url := flag.String("url", "http://127.0.0.1:17321/mcp", "")
	tokenFile := flag.String("token-file", "", "")
	tool := flag.String("tool", "hs2_window_list", "")
	argsJSON := flag.String("args", "{}", "")
	clients := flag.Int("clients", 2, "")
	calls := flag.Int("calls", 100, "")
	concurrency := flag.Int("concurrency", 2, "")
	idleSec := flag.Int("idle-seconds", 0, "")
	flag.Parse()

	tok, err := config.ReadTokenFile(*tokenFile)
	if err != nil {
		fatal(err)
	}
	ctx := context.Background()

	switch *mode {
	case "resilience":
		s1, err := connect(ctx, *url, tok)
		if err != nil {
			fatal(err)
		}
		s2, err := connect(ctx, *url, tok)
		if err != nil {
			fatal(err)
		}
		_ = s1.Close()
		r1, e1 := s2.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_window_list", Arguments: map[string]any{}})
		// Restart service via launchctl kickstart; stateless HTTP session s2 must keep working or reconnect cleanly.
		uid := os.Getuid()
		_ = exec.Command("/bin/launchctl", "kickstart", "-k", fmt.Sprintf("gui/%d/local.hs2-pilot.daemon", uid)).Run()
		var r3err error
		var s3 *mcp.ClientSession
		for i := 0; i < 40; i++ {
			time.Sleep(250 * time.Millisecond)
			s3, r3err = connect(ctx, *url, tok)
			if r3err == nil {
				break
			}
		}
		var s3err error
		if s3 != nil {
			defer s3.Close()
			var rr *mcp.CallToolResult
			rr, s3err = s3.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_window_list", Arguments: map[string]any{}})
			if rr != nil && rr.IsError {
				s3err = fmt.Errorf("tool returned isError")
			}
		}
		_ = s2.Close()
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": e1 == nil && r1 != nil && !r1.IsError && r3err == nil && s3err == nil, "s2AfterPeerCloseOK": e1 == nil, "reconnectErr": fmt.Sprint(r3err), "s3CallErr": fmt.Sprint(s3err)})
	case "call":
		cs, err := connect(ctx, *url, tok)
		if err != nil {
			fatal(err)
		}
		defer cs.Close()
		lt, err := cs.ListTools(ctx, nil)
		if err != nil {
			fatal(err)
		}
		var names []string
		for _, t := range lt.Tools {
			names = append(names, t.Name)
		}
		sort.Strings(names)
		var params map[string]any
		_ = json.Unmarshal([]byte(*argsJSON), &params)
		res, callErr := cs.CallTool(ctx, &mcp.CallToolParams{Name: *tool, Arguments: params})
		isErr := callErr != nil || (res != nil && res.IsError)
		out := map[string]any{"tools": names, "callErr": fmt.Sprint(callErr), "isError": isErr}
		if callErr == nil && res != nil {
			out["structured"] = res.StructuredContent
		}
		enc := json.NewEncoder(os.Stdout)
		_ = enc.Encode(out)
	case "mcpcheck":
		var sessions []*mcp.ClientSession
		defer func() {
			for _, s := range sessions {
				_ = s.Close()
			}
		}()
		for i := 0; i < *clients; i++ {
			cs, err := connect(ctx, *url, tok)
			if err != nil {
				fatal(err)
			}
			defer cs.Close()
			sessions = append(sessions, cs)
			lt, err := cs.ListTools(ctx, nil)
			if err != nil || len(lt.Tools) == 0 {
				fatal(fmt.Errorf("tools/list failed: %v", err))
			}
		}
		// Sequential calls per session.
		lat := []float64{}
		errs := 0
		errSamples := []string{}
		for i := 0; i < *calls; i++ {
			cs := sessions[i%len(sessions)]
			t0 := time.Now()
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: *tool, Arguments: map[string]any{}})
			lat = append(lat, float64(time.Since(t0).Microseconds())/1000.0)
			if err != nil || res.IsError {
				errs++
				if len(errSamples) < 5 {
					errSamples = append(errSamples, fmt.Sprintf("err=%v res=%+v", err, res))
				}
			}
		}
		sort.Float64s(lat)
		// Simultaneous calls across two clients must not cross results.
		var wg sync.WaitGroup
		crossErrs := 0
		var mu sync.Mutex
		for g := 0; g < *concurrency; g++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				cs := sessions[idx%len(sessions)]
				wantTool := "hs2_window_list"
				args := map[string]any{}
				if idx%2 == 1 {
					wantTool = "hs2_screen_list"
				}
				res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: wantTool, Arguments: args})
				mu.Lock()
				defer mu.Unlock()
				if err != nil || res.IsError {
					crossErrs++
					return
				}
				sc, _ := res.StructuredContent.(map[string]any)
				if wantTool == "hs2_window_list" {
					if _, ok := sc["windows"]; !ok {
						crossErrs++
					}
				} else if _, ok := sc["screens"]; !ok {
					crossErrs++
				}
			}(g)
		}
		wg.Wait()
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": true, "persistentClients": len(sessions), "sequentialCalls": *calls,
			"errors": errs, "concurrentErrors": crossErrs,
			"p50ms": round3(percentile(lat, 0.5)), "p95ms": round3(percentile(lat, 0.95)), "errSamples": errSamples,
		})
	case "memload":
		var sessions []*mcp.ClientSession
		defer func() {
			for _, s := range sessions {
				_ = s.Close()
			}
		}()
		for i := 0; i < *clients; i++ {
			cs, err := connect(ctx, *url, tok)
			if err != nil {
				fatal(err)
			}
			sessions = append(sessions, cs)
		}
		if *idleSec > 0 {
			time.Sleep(time.Duration(*idleSec) * time.Second)
		}
		errCount := 0
		for i := 0; i < *calls; i++ {
			res, err := sessions[i%len(sessions)].CallTool(ctx, &mcp.CallToolParams{Name: *tool, Arguments: map[string]any{}})
			if err != nil || res.IsError {
				errCount++
			}
		}
		// Keep sessions alive briefly after load so RSS can be sampled by caller if desired.
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": errCount == 0, "clients": len(sessions), "calls": *calls, "errors": errCount})
	}
}

func round3(v float64) float64 {
	return float64(int(v*1000+0.5)) / 1000
}

func fatal(err error) {
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": false, "error": err.Error()})
	os.Exit(1)
}
