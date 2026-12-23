package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"hs2-pilot/internal/protocol"
)

const MaxOutputBytes = 1 << 20

type RunResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

type Runner interface {
	Run(ctx context.Context, path string, stdin []byte) (RunResult, error)
}

type ExecRunner struct{}

type limitedBuffer struct {
	buf    bytes.Buffer
	limit  int
	cancel context.CancelFunc
	full   bool
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	if w.full {
		return len(p), nil
	}
	remain := w.limit - w.buf.Len()
	if len(p) > remain {
		w.buf.Write(p[:remain])
		w.full = true
		if w.cancel != nil {
			w.cancel()
		}
		return len(p), nil
	}
	w.buf.Write(p)
	return len(p), nil
}

func (ExecRunner) Run(ctx context.Context, path string, stdin []byte) (RunResult, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(runCtx, path, "--no-prompt")
	cmd.Stdin = bytes.NewReader(stdin)
	out := &limitedBuffer{limit: MaxOutputBytes, cancel: cancel}
	errBuf := &limitedBuffer{limit: 64 * 1024, cancel: cancel}
	cmd.Stdout = out
	cmd.Stderr = errBuf
	cmd.Env = append(os.Environ(), "LANG=en_US.UTF-8", "LC_ALL=en_US.UTF-8")
	err := cmd.Start()
	if err != nil {
		return RunResult{}, err
	}
	err = cmd.Wait()
	exitCode := 0
	if err != nil {
		exitCode = 1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		}
	}
	if runCtx.Err() != nil {
		return RunResult{Stdout: out.buf.Bytes(), Stderr: errBuf.buf.Bytes(), ExitCode: exitCode}, runCtx.Err()
	}
	if out.full || errBuf.full {
		return RunResult{Stdout: out.buf.Bytes(), Stderr: errBuf.buf.Bytes(), ExitCode: exitCode}, errors.New("output limit exceeded")
	}
	return RunResult{Stdout: out.buf.Bytes(), Stderr: errBuf.buf.Bytes(), ExitCode: exitCode}, nil
}

type Bridge struct {
	HS2Path      string
	PilotJS      string
	BundleID     string
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	Runner       Runner
}

type CallError struct {
	Code          string
	Message       string
	Recovery      string
	OutcomeUnknown bool
}

func (e *CallError) Error() string { return e.Code + ": " + e.Message }

func New(hs2Path string, pilotJS, bundleID string) *Bridge {
	return &Bridge{
		HS2Path:      hs2Path,
		PilotJS:      pilotJS,
		BundleID:     bundleID,
		ReadTimeout:  3 * time.Second,
		WriteTimeout: 5 * time.Second,
		Runner:       ExecRunner{},
	}
}

func IsWriteOp(op string) bool {
	switch op {
	case "windows.applyFrames", "window.focus", "preview.bridge", "notify.enqueue", "config.reload", "dev.scenario":
		return true
	}
	return false
}

func (b *Bridge) BuildExpression(rawRequest []byte) string {
	lit, _ := json.Marshal(string(rawRequest))
	bid, _ := json.Marshal(b.BundleID)
	return "(function(){" + strings.TrimSpace(b.PilotJS) + ";return __hs2Pilot.run(JSON.parse(" + string(lit) + ")," + string(bid) + ");})()\n"
}

func (b *Bridge) Call(ctx context.Context, op string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	rid := "r_" + randomHex(12)
	req := protocol.Request{ProtocolVersion: protocol.Version, RequestID: rid, Op: op, Args: args, BundleID: b.BundleID}
	if rawArgs, merr := json.Marshal(args); merr == nil {
		var norm map[string]any
		if json.Unmarshal(rawArgs, &norm) == nil {
			req.Args = norm
		}
	}
	if err := protocol.ValidateRequest(&req); err != nil {
		if ce, ok := err.(*protocol.CodedError); ok {
			return nil, &CallError{Code: ce.Code, Message: ce.Message, Recovery: ce.Recovery}
		}
		return nil, &CallError{Code: "INVALID_ARGUMENT", Message: err.Error()}
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, &CallError{Code: "INVALID_ARGUMENT", Message: err.Error()}
	}
	if len(raw) > protocol.MaxRequestBytes {
		return nil, &CallError{Code: "REQUEST_TOO_LARGE", Message: "request exceeds 64 KiB"}
	}
	if strings.ContainsAny(b.PilotJS, "\r\n") {
		return nil, &CallError{Code: "BUNDLE_INVALID", Message: "embedded pilot.js is not single-line"}
	}
	timeout := b.ReadTimeout
	if IsWriteOp(op) {
		timeout = b.WriteTimeout
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	rr, runErr := b.Runner.Run(cctx, b.HS2Path, []byte(b.BuildExpression(raw)))
	elapsed := time.Since(start)
	_ = elapsed
	if cctx.Err() != nil {
		return nil, &CallError{
			Code:           "TIMEOUT",
			Message:        fmt.Sprintf("%s timed out after %s", op, timeout),
			Recovery:       "read back window state before retrying; do not blindly repeat writes",
			OutcomeUnknown: IsWriteOp(op),
		}
	}
	if runErr != nil {
		return nil, &CallError{Code: "BRIDGE_RUN_ERROR", Message: sanitize(runErr.Error()), Recovery: "run hs2-pilot doctor --json"}
	}
	return ParseOutput(rr.Stdout, rr.ExitCode, string(rr.Stderr), rid, b.BundleID)
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func sanitize(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > 400 {
		s = string(r[:400])
	}
	return s
}

func ParseOutput(stdout []byte, exitCode int, stderr string, expectedReqID, expectedBundleID string) (any, error) {
	if len(stdout) > MaxOutputBytes {
		return nil, &CallError{Code: "OUTPUT_TOO_LARGE", Message: "hs2 output exceeded 1 MiB"}
	}
	if exitCode != 0 {
		text := sanitize(string(stdout))
		if text == "" {
			text = sanitize(stderr)
		}
		if exitCode == 1 {
			return nil, &CallError{Code: "IPC_UNAVAILABLE", Message: text, Recovery: "start Hammerspoon 2 and enable hs.ipc.start(), then run hs2-pilot doctor --json"}
		}
		return nil, &CallError{Code: "JS_EXCEPTION", Message: text, Recovery: "inspect hs2 stderr and run diagnostics"}
	}
	lines := strings.Split(strings.ReplaceAll(string(stdout), "\r\n", "\n"), "\n")
	var matched []map[string]any
	wrongID := false
	seenEnvelope := false
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			return nil, &CallError{Code: "PROTOCOL_ERROR", Message: "malformed or truncated JSON line in hs2 output"}
		}
		_, hasPV := m["protocolVersion"]
		_, hasRID := m["requestId"]
		if !hasPV && !hasRID {
			continue
		}
		seenEnvelope = true
		rid, _ := m["requestId"].(string)
		if rid != expectedReqID {
			wrongID = true
			continue
		}
		matched = append(matched, m)
	}
	if wrongID || len(matched) != 1 || !seenEnvelope {
		return nil, &CallError{Code: "PROTOCOL_ERROR", Message: fmt.Sprintf("expected exactly one matching response (got %d, wrongID=%v)", len(matched), wrongID), Recovery: "check for concurrent hs2 writers or interrupted IPC output"}
	}
	m := matched[0]
	pv, ok := m["protocolVersion"].(float64)
	bid, bidOK := m["bundleId"].(string)
	if !ok || int(pv) != protocol.Version || !bidOK || bid != expectedBundleID {
		return nil, &CallError{Code: "BUNDLE_MISMATCH", Message: "response version or bundleId mismatch"}
	}
	okVal, okBool := m["ok"].(bool)
	if !okBool {
		return nil, &CallError{Code: "PROTOCOL_ERROR", Message: "response missing boolean ok"}
	}
	if !okVal {
		errObj, _ := m["error"].(map[string]any)
		code, _ := errObj["code"].(string)
		msg, _ := errObj["message"].(string)
		rec, _ := errObj["recovery"].(string)
		if code == "" {
			code = "RUNTIME_ERROR"
		}
		return nil, &CallError{Code: code, Message: sanitize(msg), Recovery: rec}
	}
	data, ok := m["data"]
	if !ok {
		return nil, nil
	}
	return data, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

