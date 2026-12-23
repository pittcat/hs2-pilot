package devcfg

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
	"path/filepath"
	"strings"
	"time"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

const (
	DefaultDevEntry = "src/bundle.ts"
	BuildTimeout    = 60 * time.Second
	buildStreamCap  = 64 * 1024
)

type Builder struct {
	Cfg         config.Config
	ToolsDir    string
	Timeout     time.Duration
	LookPathFn  func(string) (string, error)
	CommandHook func(cmd *exec.Cmd)
}

type streamCap struct {
	buf bytes.Buffer
	max int
}

func (w *streamCap) Write(p []byte) (int, error) {
	remain := w.max - w.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			w.buf.Write(p[:remain])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

func randHexSuffix(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func NewBuildID() string {
	return "b-" + time.Now().UTC().Format("20060102T150405") + "-" + randHexSuffix(4)
}

func (b *Builder) projectAndCandidate() (projDir, candidate, nodePath, scriptPath string, err error) {
	projDir = b.Cfg.DevProjectDir
	if projDir == "" || !filepath.IsAbs(projDir) || filepath.Clean(projDir) == "/" {
		return "", "", "", "", errors.New("devProjectDir must be a configured absolute non-root directory")
	}
	candidate = b.Cfg.DevCandidatePath
	if candidate == "" {
		candidate = filepath.Join(projDir, "dist", "bundle.js")
	}
	candidate = filepath.Clean(candidate)
	candAbs, aerr := filepath.Abs(candidate)
	if aerr != nil {
		return "", "", "", "", aerr
	}
	if checkRegularNoSymlink(projDir) != nil {
		return "", "", "", "", errors.New("devProjectDir must exist and not be a symlink")
	}
	if rel, rerr := filepath.Rel(projDir, candAbs); rerr != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", "", "", "", errors.New("candidate path must be inside devProjectDir")
	}
	// Check existing ancestors between projDir and candidate for symlinks.
	relDir := filepath.Dir(candAbs)
	relFromProj, _ := filepath.Rel(projDir, relDir)
	cur := projDir
	if relFromProj != "." {
		for _, part := range strings.Split(relFromProj, string(filepath.Separator)) {
			cur = filepath.Join(cur, part)
			if fi, lerr := os.Lstat(cur); lerr == nil {
				if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
					return "", "", "", "", errors.New("candidate parent directory must be a real directory without symlinks")
				}
			} else if os.IsNotExist(lerr) {
				break
			}
		}
	}
	if fi, lerr := os.Lstat(candAbs); lerr == nil && (fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular()) {
		return "", "", "", "", errors.New("candidate path must be a regular non-symlink file")
	}

	nodePath = b.Cfg.DevNodePath
	look := b.LookPathFn
	if look == nil {
		look = exec.LookPath
	}
	if nodePath == "" {
		nodePath, err = look("node")
		if err != nil || nodePath == "" {
			return "", "", "", "", errors.New("node binary not found for configured dev build")
		}
	}
	toolsDir := b.ToolsDir
	if toolsDir == "" {
		toolsDir = b.Cfg.DevToolsDir
	}
	if toolsDir == "" {
		return "", "", "", "", errors.New("devToolsDir is not configured; run hs2-pilot dev setup first")
	}
	scriptPath = filepath.Join(toolsDir, "build-config.mjs")
	if err := checkRegularNoSymlink(scriptPath); err != nil {
		return "", "", "", "", fmt.Errorf("fixed build tool build-config.mjs is not a regular non-symlink file: %w", err)
	}
	return filepath.Clean(projDir), candAbs, nodePath, scriptPath, nil
}

func checkRegularNoSymlink(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("symlink not allowed")
	}
	if !fi.Mode().IsRegular() && !fi.IsDir() {
		return errors.New("not a regular file")
	}
	return nil
}

func (b *Builder) validateEntry(projDir, entry string) (string, error) {
	if entry == "" {
		entry = b.Cfg.DevEntry
	}
	if entry == "" {
		entry = DefaultDevEntry
	}
	if len(entry) > 200 || strings.Contains(entry, "\\") || strings.ContainsAny(entry, "\x00\r\n") {
		return "", protocol.E("INVALID_ARGUMENT", "entry must be a clean relative .ts path", "")
	}
	if filepath.IsAbs(entry) || strings.HasPrefix(entry, "/") {
		return "", protocol.E("INVALID_ARGUMENT", "entry must be relative to devProjectDir, not absolute", "")
	}
	clean := filepath.Clean(entry)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", protocol.E("INVALID_ARGUMENT", "entry must not traverse outside devProjectDir", "")
	}
	if strings.ToLower(filepath.Ext(clean)) != ".ts" {
		return "", protocol.E("INVALID_ARGUMENT", "entry must have a .ts extension", "")
	}
	absEntry := filepath.Join(projDir, clean)
	if rel, err := filepath.Rel(projDir, absEntry); err != nil || strings.HasPrefix(rel, "..") {
		return "", protocol.E("INVALID_ARGUMENT", "entry escapes devProjectDir", "")
	}
	// Reject symlinks in every component below devProjectDir.
	cur := projDir
	parts := strings.Split(clean, string(filepath.Separator))
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return "", protocol.E("INVALID_ARGUMENT", "entry does not exist: "+clean, "check the relative .ts entry path inside devProjectDir")
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", protocol.E("INVALID_ARGUMENT", "entry path must not contain symlinks: "+clean, "")
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return "", protocol.E("INVALID_ARGUMENT", "entry parent is not a directory", "")
		}
		if i == len(parts)-1 && (!fi.Mode().IsRegular() || fi.Size() > 1<<20) {
			return "", protocol.E("INVALID_ARGUMENT", "entry must be a regular file up to 1 MiB", "")
		}
	}
	resolved, rerr := filepath.EvalSymlinks(absEntry)
	projResolved, perr := filepath.EvalSymlinks(projDir)
	if rerr != nil || perr != nil || (resolved != projResolved && !strings.HasPrefix(resolved, projResolved+string(filepath.Separator))) {
		return "", protocol.E("INVALID_ARGUMENT", "entry resolves outside devProjectDir", "")
	}
	return absEntry, nil
}

// Build compiles and syntax-checks a candidate bundle without deploying or reloading it.
func (b *Builder) Build(ctx context.Context, entry string) (map[string]any, error) {
	projDir, candidate, nodePath, scriptPath, err := b.projectAndCandidate()
	if err != nil {
		return nil, protocol.E("INVALID_CONFIG", err.Error(), "run hs2-pilot dev setup --test-dir <isolated-dir> to configure dev project paths")
	}
	absEntry, err := b.validateEntry(projDir, entry)
	if err != nil {
		return nil, err
	}
	buildID := NewBuildID()
	timeout := b.Timeout
	if timeout <= 0 {
		timeout = BuildTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, nodePath, scriptPath,
		"--entry", absEntry, "--out", candidate, "--build-id", buildID, "--project-dir", projDir)
	cmd.WaitDelay = 1 * time.Second
	cmd.Dir = projDir
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin", "LANG=en_US.UTF-8"}
	stdout := &streamCap{max: buildStreamCap}
	stderr := &streamCap{max: buildStreamCap}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if b.CommandHook != nil {
		b.CommandHook(cmd)
	}
	runErr := cmd.Run()
	if cctx.Err() == context.DeadlineExceeded {
		return nil, &protocol.CodedError{
			Code:    "BUILD_TIMEOUT",
			Message: fmt.Sprintf("candidate build exceeded %s timeout; previous candidate and running bundle untouched", timeout),
			Data: map[string]any{
				"buildId": buildID, "stage": "build", "deployed": false,
				"candidateUnchanged": true, "runningUnchanged": true,
			},
		}
	}
	m := parseLastJSON(stdout.buf.String())
	if runErr != nil || m == nil || m["ok"] != true {
		code := "CONFIG_BUILD_FAILED"
		msg := "candidate build failed; previous candidate and running bundle untouched"
		diagnostics := []any{}
		stage := "build"
		if m != nil {
			if s, ok := m["stage"].(string); ok && s != "" {
				stage = s
			}
			if d, ok := m["diagnostics"].([]any); ok && len(d) > 0 {
				diagnostics = sanitizeDiagnostics(d, projDir)
			}
			if ms, ok := m["message"].(string); ok && ms != "" {
				msg = redact(ms)
			}
		} else if stderr.buf.Len() > 0 {
			msg = redact(stderr.buf.String())
		}
		if len(diagnostics) == 0 {
			diagnostics = append(diagnostics, map[string]any{
				"file": absEntryDisplay(projDir, absEntry), "line": 1, "column": 1, "code": "BUILD_FAILED",
				"message": msg, "stage": stage,
			})
		}
		return nil, &protocol.CodedError{
			Code: code, Message: msg,
			Recovery: "fix the reported TypeScript/source diagnostics and run hs2-pilot dev build again; do not reload until build succeeds",
			Data: map[string]any{
				"buildId": buildID, "stage": stage, "diagnostics": diagnostics, "deployed": false,
				"candidateUnchanged": true, "runningUnchanged": true,
			},
		}
	}
	relEntry, _ := filepath.Rel(projDir, absEntry)
	outCandidate, _ := m["candidatePath"].(string)
	if outCandidate == "" {
		outCandidate = candidate
	}
	var bytesCount int64
	switch n := m["bytes"].(type) {
	case float64:
		bytesCount = int64(n)
	}
	if bytesCount == 0 {
		if fi, statErr := os.Stat(candidate); statErr == nil {
			bytesCount = fi.Size()
		}
	}
	return map[string]any{
		"built": true, "buildId": buildID, "entry": filepath.ToSlash(relEntry),
		"candidatePath": outCandidate, "bytes": bytesCount,
		"diagnostics": []any{}, "deployed": false,
		"dtsSha256": m["dtsSha256"], "sourceMap": m["sourceMap"],
	}, nil
}

func absEntryDisplay(projDir, abs string) string {
	rel, err := filepath.Rel(projDir, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return filepath.Base(abs)
	}
	return filepath.ToSlash(rel)
}

func sanitizeDiagnostics(raw []any, projDir string) []any {
	out := make([]any, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		file := absEntryDisplay(projDir, asString(m["file"]))
		if f := asString(m["file"]); strings.Contains(f, string(filepath.Separator)) || strings.HasPrefix(f, "/") {
			if rel, err := filepath.Rel(projDir, f); err == nil && !strings.HasPrefix(rel, "..") {
				file = filepath.ToSlash(rel)
			} else {
				file = redact(f)
			}
		}
		out = append(out, map[string]any{
			"file": file, "line": toInt(m["line"], 1), "column": toInt(m["column"], 1),
			"code": asStringDefault(m["code"], "BUILD_ERROR"), "message": redact(asString(m["message"])),
			"stage": asStringDefault(m["stage"], "typecheck"),
		})
	}
	if out == nil {
		out = []any{}
	}
	return out
}

func parseLastJSON(s string) map[string]any {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "{") {
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil {
				return m
			}
		}
	}
	return nil
}

func asString(v any) string { s, _ := v.(string); return s }
func asStringDefault(v any, def string) string {
	s, ok := v.(string)
	if !ok || s == "" {
		return def
	}
	return s
}
func toInt(v any, def int) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return def
}
