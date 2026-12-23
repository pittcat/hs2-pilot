package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hs2-pilot/internal/client"
	"hs2-pilot/internal/config"
)

func median(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	return cp[len(cp)/2]
}

func currentDaemonPID() (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(filepath.Join(home, "Library", "Caches", "hs2-pilot", "service.lock"))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(data)))
}

func rssMiB(pid int) (float64, error) {
	out, err := exec.Command("/bin/ps", "-o", "rss=", "-p", strconv.Itoa(pid)).CombinedOutput()
	if err != nil {
		return 0, err
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || f <= 0 {
		return 0, fmt.Errorf("invalid rss sample %q", string(out))
	}
	return f / 1024.0, nil
}

func commBasenameCount(target string) int {
	out, _ := exec.Command("/bin/ps", "-axo", "comm=").CombinedOutput()
	cnt := 0
	for _, line := range strings.Split(string(out), "\n") {
		s := strings.TrimSpace(line)
		base := s
		if i := strings.LastIndex(s, "/"); i >= 0 {
			base = s[i+1:]
		}
		if base == target {
			cnt++
		}
	}
	return cnt
}

func serviceProcCount() int { return commBasenameCount("hs2-pilot") }
func hs2ChildCount() int    { return commBasenameCount("hs2") }

func connect(ctx context.Context, url, token string) (*mcp.ClientSession, error) {
	cl := mcp.NewClient(&mcp.Implementation{Name: "hs2-pilot-memrunner", Version: "1"}, nil)
	hc := client.HTTPClient(token)
	hc.Timeout = 30 * time.Second
	return cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: hc, MaxRetries: 0}, nil)
}

type sampler struct {
	pid         int
	invalid     bool
	mu          sync.Mutex
	samples     []float64
}

func (s *sampler) take() (float64, bool) {
	pidNow, err := currentDaemonPID()
	if err != nil || pidNow != s.pid {
		s.mu.Lock()
		s.invalid = true
		s.mu.Unlock()
		return 0, false
	}
	r, err := rssMiB(s.pid)
	if err != nil {
		s.mu.Lock()
		s.invalid = true
		s.mu.Unlock()
		return 0, false
	}
	s.mu.Lock()
	s.samples = append(s.samples, r)
	s.mu.Unlock()
	return r, true
}

func main() {
	phase := flag.String("phase", "all", "all|idle|shared|sustained")
	pidFlag := flag.Int("pid", 0, "expected daemon PID (optional; defaults to service.lock pid)")
	idleBaseline := flag.Float64("idle-median", 0, "existing clean idle baseline median for delta computation")
	url := flag.String("url", "http://127.0.0.1:17321/mcp", "")
	tokenFile := flag.String("token-file", "", "")
	idleSec := flag.Int("idle-sec", 300, "")
	shareSec := flag.Int("share-sec", 60, "")
	roundIdleSec := flag.Int("round-idle-sec", 20, "")
	outPath := flag.String("out", "", "")
	flag.Parse()

	tok, err := config.ReadTokenFile(*tokenFile)
	if err != nil {
		panic(err)
	}
	pid := *pidFlag
	if pid == 0 {
		pid, err = currentDaemonPID()
		if err != nil {
			panic(err)
		}
	}
	s := &sampler{pid: pid}
	ctx := context.Background()
	out := map[string]any{
		"sampleTool": "macOS /bin/ps RSS (KiB), PID verified against service.lock on every sample",
		"arch": "darwin/arm64", "servicePid": pid, "phase": *phase, "unexpectedRestarts": 0,
	}

	if *phase == "all" || *phase == "idle" {
		warm, err := connect(ctx, *url, tok)
		if err != nil {
			panic(err)
		}
		for i := 0; i < 10; i++ {
			_, _ = warm.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_window_list", Arguments: map[string]any{}})
		}
		_ = warm.Close()
		time.Sleep(3 * time.Second)
		hs2PeakIdle := 0
		startIdle := time.Now()
		for time.Since(startIdle) < time.Duration(*idleSec)*time.Second {
			_, ok := s.take()
			if !ok {
				out["unexpectedRestarts"] = 1
				out["valid"] = false
				writeOut(out, *outPath)
				os.Exit(3)
			}
			if c := hs2ChildCount(); c > hs2PeakIdle {
				hs2PeakIdle = c
			}
			time.Sleep(time.Second)
		}
		samples := s.samples
		last60Start := len(samples) - 60
		if last60Start < 0 {
			last60Start = 0
		}
		idleMedian := median(samples[last60Start:])
		idleFirstMedian := median(samples[:min(60, len(samples))])
		out["idle"] = map[string]any{
			"durationSec": *idleSec, "last1MinMedianMiB": round2(idleMedian), "first1MinMedianMiB": round2(idleFirstMedian),
			"targetLe30MiB": idleMedian > 0 && idleMedian <= 30.0, "hs2ChildrenPeakDuringIdle": hs2PeakIdle, "serviceProcCount": serviceProcCount(),
		}
		*idleBaseline = idleMedian
	}

	if *phase == "all" || *phase == "shared" {
		shared := []map[string]any{}
		for _, n := range []int{1, 5, 10} {
			before := len(s.samples)
			sessions := []*mcp.ClientSession{}
			for i := 0; i < n; i++ {
				cs, err := connect(ctx, *url, tok)
				if err != nil {
					panic(err)
				}
				sessions = append(sessions, cs)
				_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_window_list", Arguments: map[string]any{}})
			}
			t0 := time.Now()
			for time.Since(t0) < time.Duration(*shareSec)*time.Second {
				_, ok := s.take()
				if !ok {
					for _, cs := range sessions {
						_ = cs.Close()
					}
					out["unexpectedRestarts"] = 1
					out["valid"] = false
					writeOut(out, *outPath)
					os.Exit(3)
				}
				time.Sleep(time.Second)
			}
			med := median(s.samples[before:])
			shared = append(shared, map[string]any{
				"clients": n, "sampleSec": *shareSec, "medianRSSMiB": round2(med),
				"deltaVsIdleMiB": round2(med - *idleBaseline), "deltaTargetLe10MiB": med > 0 && (med-*idleBaseline) <= 10.0,
				"serviceProcCount": serviceProcCount(),
			})
			for _, cs := range sessions {
				_ = cs.Close()
			}
			time.Sleep(2 * time.Second)
		}
		out["shared"] = shared
	}

	if *phase == "all" || *phase == "sustained" {
		sessions := []*mcp.ClientSession{}
		for i := 0; i < 10; i++ {
			cs, err := connect(ctx, *url, tok)
			if err != nil {
				panic(err)
			}
			sessions = append(sessions, cs)
		}
		rounds := []map[string]any{}
		prevMed := *idleBaseline
		for r := 1; r <= 3; r++ {
			lats := []float64{}
			var lmu sync.Mutex
			errCount := 0
			var eMu sync.Mutex
			peakRSS := 0.0
			peakChildren := 0
			invalidFlag := false
			stopSample := make(chan struct{})
			var swg sync.WaitGroup
			swg.Add(1)
			go func() {
				defer swg.Done()
				for {
					select {
					case <-stopSample:
						return
					default:
						pidNow, perr := currentDaemonPID()
						rss, rerr := rssMiB(pid)
						hc := hs2ChildCount()
						lmu.Lock()
						if perr != nil || rerr != nil || pidNow != pid {
							invalidFlag = true
						}
						if rss > peakRSS {
							peakRSS = rss
						}
						if hc > peakChildren {
							peakChildren = hc
						}
						lmu.Unlock()
						time.Sleep(50 * time.Millisecond)
					}
				}
			}()
			var wg sync.WaitGroup
			for c := 0; c < 10; c++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					cs := sessions[idx]
					for k := 0; k < 100; k++ {
						t0 := time.Now()
						res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "hs2_window_list", Arguments: map[string]any{}})
						dt := float64(time.Since(t0).Microseconds()) / 1000.0
						lmu.Lock()
						lats = append(lats, dt)
						lmu.Unlock()
						if err != nil || res.IsError {
							eMu.Lock()
							errCount++
							eMu.Unlock()
						}
					}
				}(c)
			}
			wg.Wait()
			close(stopSample)
			swg.Wait()
			if invalidFlag || len(lats) == 0 {
				for _, cs := range sessions {
					_ = cs.Close()
				}
				out["unexpectedRestarts"] = 1
				out["valid"] = false
				writeOut(out, *outPath)
				os.Exit(3)
			}
			sort.Float64s(lats)
			p50 := lats[len(lats)/2]
			p95 := lats[int(float64(len(lats)-1)*0.95)]
			// Poll RSS every 1s during post-round idle settle to track sustained RSS accurately.
			roundRSS := []float64{}
			settleStart := time.Now()
			for time.Since(settleStart) < time.Duration(*roundIdleSec)*time.Second {
				r, ok := s.take()
				if !ok {
					for _, cs := range sessions {
						_ = cs.Close()
					}
					out["unexpectedRestarts"] = 1
					out["valid"] = false
					writeOut(out, *outPath)
					os.Exit(3)
				}
				roundRSS = append(roundRSS, r)
				time.Sleep(time.Second)
			}
			if len(roundRSS) == 0 {
				roundRSS = append(roundRSS, rssMiBMust(pid))
			}
			med := median(roundRSS)
			rounds = append(rounds, map[string]any{
				"round": r, "totalQueries": 1000, "errors": errCount, "p50ms": round2(p50), "p95ms": round2(p95),
				"servicePeakRSSMiB": round2(peakRSS), "hs2ChildPeakConcurrent": peakChildren,
				"postRoundIdleMedianMiB": round2(med), "deltaVsInitialIdleMiB": round2(med - *idleBaseline), "deltaVsPrevRoundMiB": round2(med - prevMed),
				"roundIdleSec": *roundIdleSec,
			})
			prevMed = med
		}
		out["sustainedRounds"] = rounds
		for _, cs := range sessions {
			_ = cs.Close()
		}
		time.Sleep(3 * time.Second)
		vals := []float64{}
		for i := 0; i < 5; i++ {
			vals = append(vals, rssMiBMust(pid))
			time.Sleep(500 * time.Millisecond)
		}
		out["finalIdleRSSMiB"] = round2(median(vals))
	}
	out["valid"] = true
	writeOut(out, *outPath)
	fmt.Println("ok")
}

func rssMiBMust(pid int) float64 {
	r, err := rssMiB(pid)
	if err != nil {
		return 0
	}
	return r
}

func writeOut(out map[string]any, path string) {
	data, _ := json.MarshalIndent(out, "", "  ")
	if path != "" {
		_ = os.WriteFile(path, data, 0644)
	}
}

func round2(v float64) float64 { return float64(int(v*100+0.5)) / 100 }

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
