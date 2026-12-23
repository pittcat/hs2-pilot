package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hs2-pilot/internal/assets"
	"hs2-pilot/internal/client"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/devcfg"
	"hs2-pilot/internal/protocol"
)

func findToolsDir(cfg config.Config, explicit string) (string, error) {
	var cands []string
	if explicit != "" {
		cands = append(cands, explicit)
	}
	if cfg.DevToolsDir != "" {
		cands = append(cands, cfg.DevToolsDir)
	}
	if env := os.Getenv("HS2_PILOT_TOOLS_DIR"); env != "" {
		cands = append(cands, env)
	}
	if cwd, err := os.Getwd(); err == nil {
		cands = append(cands, filepath.Join(cwd, "tools"))
	}
	if exe, err := os.Executable(); err == nil {
		ed := filepath.Dir(exe)
		cands = append(cands, filepath.Join(ed, "tools"), filepath.Join(ed, "..", "tools"))
	}
	for _, d := range cands {
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		if fi, err := os.Stat(filepath.Join(abs, "index-api.mjs")); err == nil && !fi.IsDir() {
			return abs, nil
		}
	}
	return "", protocol.E("TOOLS_NOT_FOUND", "could not find local index-api.mjs tool directory; pass --tools-dir", "pass --tools-dir pointing to the hs2-pilot repo tools directory")
}

type capBuffer struct {
	buf bytes.Buffer
	max int
}

func (w *capBuffer) Write(p []byte) (int, error) {
	remain := w.max - w.buf.Len()
	if remain <= 0 {
		return len(p), nil
	}
	if len(p) > remain {
		w.buf.Write(p[:remain])
		return len(p), nil
	}
	w.buf.Write(p)
	return len(p), nil
}

func runLocalTool(ctx context.Context, exe string, args []string, cwd string, timeout time.Duration) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	out := &capBuffer{max: 4 << 20}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Env = append(os.Environ(), "PATH=/usr/bin:/bin:/opt/homebrew/bin:"+os.Getenv("PATH"), "LANG=en_US.UTF-8")
	err := cmd.Run()
	if err != nil {
		return strings.TrimSpace(out.buf.String()), err
	}
	return strings.TrimSpace(out.buf.String()), nil
}

func lastJSONMap(text string) map[string]any {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if strings.HasPrefix(l, "{") {
			var m map[string]any
			if json.Unmarshal([]byte(l), &m) == nil {
				return m
			}
		}
	}
	return nil
}

func (c *cliCtx) cmdAPI(args []string) int {
	if len(args) == 0 {
		_, _ = io.WriteString(c.stdout, subHelp("api"))
		return 2
	}
	cfg := config.LoadOrDefault(c.dir)
	switch args[0] {
	case "index":
		fs := newFlagSet("api index")
		dts := fs.String("dts", "", "")
		out := fs.String("out", "", "")
		toolsDir := fs.String("tools-dir", "", "")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "invalid api index flags", "see api --help"))
		}
		if *dts == "" {
			def := "/Applications/Hammerspoon 2.app/Contents/Resources/hammerspoon.d.ts"
			if fi, err := os.Stat(def); err == nil && !fi.IsDir() {
				*dts = def
			} else {
				return c.output(nil, protocol.E("DTS_MISSING", "hammerspoon.d.ts not found at default HS2 app path; pass --dts", "pass --dts /path/to/hammerspoon.d.ts"))
			}
		}
		if *out == "" {
			if cfg.APIIndexPath != "" {
				*out = cfg.APIIndexPath
			} else {
				*out = filepath.Join(c.dir, "api-index.json")
			}
		}
		td, terr := findToolsDir(cfg, *toolsDir)
		if terr != nil {
			return c.output(nil, terr)
		}
		nodePath, nerr := exec.LookPath("node")
		if nerr != nil {
			return c.output(nil, protocol.E("NODE_MISSING", "Node.js is required only to build the API index, not for window tools", "install Node.js for development, or skip api index"))
		}
		schemasOut := filepath.Join(c.dir, "api-schemas.json")
		diffOut := filepath.Join(c.dir, "api-index-diff.json")
		text, runErr := runLocalTool(context.Background(), nodePath, []string{filepath.Join(td, "index-api.mjs"), "--dts", *dts, "--out", *out, "--schemas-out", schemasOut, "--diff-out", diffOut}, "", 90*time.Second)
		m := lastJSONMap(text)
		if runErr != nil {
			return c.output(nil, protocol.E("API_INDEX_BUILD_FAILED", "index tool failed: "+redactSnippet(text), ""))
		}
		if m == nil {
			return c.output(nil, protocol.E("API_INDEX_BUILD_FAILED", "index tool returned unparseable output", ""))
		}
		if loaded, lerr := config.Load(c.dir); lerr == nil {
			loaded.APIIndexPath = *out
			_ = config.Save(c.dir, loaded)
		}
		m["indexPath"] = *out
		m["schemasPath"] = schemasOut
		m["toolsUnchanged"] = "public MCP tools and permissions are static Go definitions and never change on index rebuild"
		return c.output(m, nil)
	case "search":
		query, limit, perr := parseSearchArgs(args[1:])
		if perr != nil {
			return c.output(nil, perr)
		}
		return c.output(c.callTool("hs2_api_search", map[string]any{"query": query, "limit": limit}, "inspect"))
	case "inspect":
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "api inspect requires <symbol>", ""))
		}
		return c.output(c.callTool("hs2_api_inspect", map[string]any{"symbol": args[1]}, "inspect"))
	}
	return c.output(nil, protocol.E("INVALID_ARGUMENT", "unknown api subcommand", ""))
}

func redactSnippet(s string) string {
	r := []rune(s)
	if len(r) > 400 {
		return string(r[:400])
	}
	return s
}

func parseSearchArgs(args []string) (string, int, error) {
	limit := 10
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--limit" && i+1 < len(args) {
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil {
				return "", 0, protocol.E("INVALID_ARGUMENT", "--limit must be integer", "")
			}
			limit = n
		} else if strings.HasPrefix(a, "--limit=") {
			n, err := strconv.Atoi(strings.TrimPrefix(a, "--limit="))
			if err != nil {
				return "", 0, protocol.E("INVALID_ARGUMENT", "--limit must be integer", "")
			}
			limit = n
		} else if strings.HasPrefix(a, "-") {
			return "", 0, protocol.E("INVALID_ARGUMENT", "unknown flag "+a, "")
		} else {
			pos = append(pos, a)
		}
	}
	if len(pos) != 1 || limit < 1 || limit > 100 {
		return "", 0, protocol.E("INVALID_ARGUMENT", "require one query and optional limit in [1,100]", "")
	}
	return pos[0], limit, nil
}

func (c *cliCtx) cmdDev(args []string) int {
	if len(args) == 0 {
		_, _ = io.WriteString(c.stdout, subHelp("dev"))
		return 2
	}
	switch args[0] {
	case "setup":
		fs := newFlagSet("dev setup")
		testDir := fs.String("test-dir", "", "")
		projDir := fs.String("project-dir", "", "")
		if err := fs.Parse(args[1:]); err != nil || *testDir == "" {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "dev setup requires --test-dir <absolute isolated dir>", ""))
		}
		absTest, err := filepath.Abs(*testDir)
		if err != nil {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", err.Error(), ""))
		}
		*testDir = absTest
		if *projDir == "" {
			*projDir = filepath.Join(absTest, "project")
		} else {
			absP, _ := filepath.Abs(*projDir)
			*projDir = absP
		}
		if err := os.MkdirAll(*projDir, 0700); err != nil {
			return c.output(nil, err)
		}
		candidate := filepath.Join(*projDir, "dist", "bundle.js")
		initPath, err := devcfg.Setup(*testDir, filepath.Join(*testDir, "bundle.js"))
		if err != nil {
			return c.output(nil, err)
		}
		cfg := config.LoadOrDefault(c.dir)
		td, terr := findToolsDir(cfg, "")
		if terr != nil {
			return c.output(nil, terr)
		}
		nodePath, _ := exec.LookPath("node")
		cfg.DevTestConfigDir = *testDir
		cfg.DevProjectDir = *projDir
		cfg.DevCandidatePath = candidate
		cfg.DevEntry = devcfg.DefaultDevEntry
		cfg.DevBuildCommand = nil
		cfg.DevNodePath = nodePath
		cfg.DevToolsDir = td
		srcDir := filepath.Join(*projDir, "src")
		if err := config.EnsurePrivateDir(srcDir); err != nil {
			return c.output(nil, err)
		}
		templateSrc := filepath.Join(td, "..", "examples", "test-config", "src")
		if entries, rerr := os.ReadDir(templateSrc); rerr == nil {
			for _, ent := range entries {
				if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".ts") {
					continue
				}
				dst := filepath.Join(srcDir, ent.Name())
				if _, statErr := os.Stat(dst); statErr == nil {
					continue
				}
				b, readErr := os.ReadFile(filepath.Join(templateSrc, ent.Name()))
				if readErr != nil {
					return c.output(nil, readErr)
				}
				if werr := config.AtomicWrite(dst, b, 0600); werr != nil {
					return c.output(nil, werr)
				}
			}
		}
		if err := config.Save(c.dir, cfg); err != nil {
			return c.output(nil, err)
		}
		if _, err := config.CreateToken(c.dir, "dev", []string{"inspect", "dev"}, false); err != nil && !strings.Contains(err.Error(), "already exists") {
			return c.output(nil, err)
		}
		builder := &devcfg.Builder{Cfg: cfg, ToolsDir: td}
		built, runErr := builder.Build(context.Background(), devcfg.DefaultDevEntry)
		if runErr != nil {
			return c.output(nil, runErr)
		}
		buildID := built["buildId"].(string)
		data, err := os.ReadFile(candidate)
		if err != nil {
			return c.output(nil, err)
		}
		if err := config.AtomicWrite(filepath.Join(*testDir, "bundle.js"), data, 0600); err != nil {
			return c.output(nil, err)
		}
		if mapData, merr := os.ReadFile(candidate + ".map"); merr == nil {
			_ = config.AtomicWrite(filepath.Join(*testDir, "bundle.js.map"), mapData, 0600)
		}
		unitDir := filepath.Join(*projDir, "test")
		if uerr := config.EnsurePrivateDir(unitDir); uerr != nil {
			return c.output(nil, uerr)
		}
		unitFile := filepath.Join(unitDir, "split-math.test.mjs")
		if _, statErr := os.Stat(unitFile); os.IsNotExist(statErr) {
			if werr := config.AtomicWrite(unitFile, []byte(devcfg.StarterUnitTestJS), 0600); werr != nil {
				return c.output(nil, werr)
			}
		}
		return c.output(map[string]any{
			"ok": true, "initPath": initPath, "activeBundle": filepath.Join(*testDir, "bundle.js"),
			"candidatePath": candidate, "entry": devcfg.DefaultDevEntry, "buildId": buildID, "devTokenFile": config.TokenFilePath(c.dir, "dev"),
			"next": []string{
				"hs2-pilot config set --dev-enabled=true",
				"hs2-pilot service install (or service restart)",
				"Switch configLocation to " + initPath + " and reload HS2 (see REPORT/dev docs; never overwrite daily init.js)",
			},
		}, nil)
	case "build":
		fs := newFlagSet("dev build")
		entry := fs.String("entry", "", "relative .ts entry inside devProjectDir")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "dev build accepts only optional --entry <relative.ts>", "see dev --help"))
		}
		m := map[string]any{}
		if *entry != "" {
			m["entry"] = *entry
		}
		return c.output(c.callTool("hs2_dev_build", m, "dev"))
	case "status":
		return c.callAndPrint(args[1:], "dev status", "hs2_config_status", map[string]any{}, "inspect")
	case "reload":
		fs := newFlagSet("dev reload")
		bid := fs.String("expected-build-id", "", "")
		if err := fs.Parse(args[1:]); err != nil || *bid == "" {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "dev reload requires --expected-build-id", ""))
		}
		return c.output(c.callTool("hs2_config_reload", map[string]any{"expectedBuildId": *bid}, "dev"))
	case "diagnostics":
		fs := newFlagSet("dev diagnostics")
		limit := fs.Int("limit", 20, "")
		after := fs.String("after", "", "")
		buildID := fs.String("build-id", "", "")
		var levels, stages multiFlag
		fs.Var(&levels, "level", "repeatable or comma-separated level")
		fs.Var(&stages, "stage", "repeatable or comma-separated stage")
		if err := fs.Parse(args[1:]); err != nil || *limit < 1 || *limit > 100 || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "limit must be in [1,100] and no positional args allowed", "see dev --help"))
		}
		m := map[string]any{"limit": *limit}
		if *after != "" {
			m["after"] = *after
		}
		if *buildID != "" {
			m["buildId"] = *buildID
		}
		if len(levels) > 0 {
			m["levels"] = []string(levels)
		}
		if len(stages) > 0 {
			m["stages"] = []string(stages)
		}
		return c.output(c.callTool("hs2_diagnostics_tail", m, "dev"))
	case "diagnose":
		fs := newFlagSet("dev diagnose")
		traceID := fs.String("trace-id", "", "")
		buildID := fs.String("build-id", "", "")
		compareTo := fs.String("compare-to", "", "")
		incState := fs.Bool("include-state", false, "")
		incEvents := fs.Bool("include-events", true, "")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "invalid dev diagnose flags", "see dev --help"))
		}
		m := map[string]any{"includeEvents": *incEvents}
		if *traceID != "" {
			m["traceId"] = *traceID
		}
		if *buildID != "" {
			m["buildId"] = *buildID
		}
		if *compareTo != "" {
			m["compareToBuildId"] = *compareTo
		}
		if *incState {
			m["includeState"] = true
		}
		return c.output(c.callTool("hs2_dev_diagnose", m, "dev"))
	case "debug":
		if len(args) < 2 || args[1] != "export" {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "expected: dev debug export [--trace-id <ID> | --run-id <ID>]", "see dev --help"))
		}
		fs := newFlagSet("dev debug export")
		traceID := fs.String("trace-id", "", "")
		runID := fs.String("run-id", "", "")
		if err := fs.Parse(args[2:]); err != nil || fs.NArg() > 0 || (*traceID != "" && *runID != "") {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "pass only --trace-id or --run-id, never both or a path", "see dev --help"))
		}
		m := map[string]any{}
		if *traceID != "" {
			m["traceId"] = *traceID
		}
		if *runID != "" {
			m["runId"] = *runID
		}
		return c.output(c.callTool("hs2_dev_debug_export", m, "dev"))
	case "inventory":
		return c.callAndPrint(args[1:], "dev inventory", "hs2_runtime_inventory", map[string]any{}, "dev")
	case "events":
		fs := newFlagSet("dev events")
		after := fs.String("after", "", "")
		limit := fs.Int("limit", 20, "")
		var types multiFlag
		fs.Var(&types, "type", "repeatable or comma-separated event type")
		if err := fs.Parse(args[1:]); err != nil || *limit < 1 || *limit > 100 || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "limit must be in [1,100] and no positional args allowed", "see dev --help"))
		}
		m := map[string]any{"limit": *limit}
		if *after != "" {
			m["after"] = *after
		}
		if len(types) > 0 {
			m["types"] = []string(types)
		}
		return c.output(c.callTool("hs2_event_tail", m, "dev"))
	case "versions":
		return c.callAndPrint(args[1:], "dev versions", "hs2_dev_versions", map[string]any{}, "dev")
	case "rollback":
		fs := newFlagSet("dev rollback")
		bid := fs.String("build-id", "", "")
		if err := fs.Parse(args[1:]); err != nil || *bid == "" || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "dev rollback requires --build-id <verified-ID>", "see dev --help"))
		}
		return c.output(c.callTool("hs2_dev_rollback", map[string]any{"buildId": *bid}, "dev"))
	case "capabilities":
		return c.callAndPrint(args[1:], "dev capabilities", "hs2_capabilities", map[string]any{}, "inspect")
	case "templates":
		fs := newFlagSet("dev templates")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "dev templates takes no arguments", ""))
		}
		return c.output(devcfg.ListTemplatesForConfig(config.LoadOrDefault(c.dir)), nil)
	case "template":
		fs := newFlagSet("dev template")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 1 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "dev template requires exactly one <name>", ""))
		}
		return c.output(devcfg.TemplateByNameForConfig(config.LoadOrDefault(c.dir), fs.Arg(0)))
	case "scaffold":
		fs := newFlagSet("dev scaffold")
		tpl := fs.String("template", "", "")
		target := fs.String("target", "", "")
		if err := fs.Parse(args[1:]); err != nil || *tpl == "" || *target == "" || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "dev scaffold requires --template <name> and --target <relative.ts>", "see dev --help"))
		}
		return c.output(c.callTool("hs2_dev_scaffold", map[string]any{"template": *tpl, "target": *target}, "dev"))
	case "test":
		fs := newFlagSet("dev test")
		suite := fs.String("suite", "integration", "")
		scenario := fs.String("scenario", "", "")
		repeat := fs.Int("repeat", 1, "")
		stopOnFailure := fs.Bool("stop-on-failure", true, "")
		traceID := fs.String("trace-id", "", "")
		list := fs.Bool("list", false, "")
		trigSrc := fs.String("trigger-source", "", "")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "invalid dev test flags", "see dev --help"))
		}
		if (*suite != "unit" && *suite != "integration") || *repeat < 1 || *repeat > 10 || (*trigSrc != "" && *trigSrc != "direct" && *trigSrc != "physical") {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "suite must be unit|integration, repeat in [1,10], trigger-source direct|physical", "see dev --help"))
		}
		m := map[string]any{"suite": *suite, "repeat": *repeat, "stopOnFailure": *stopOnFailure}
		if *scenario != "" {
			m["scenario"] = *scenario
		}
		if *traceID != "" {
			m["traceId"] = *traceID
		}
		if *list {
			m["list"] = true
		}
		if *trigSrc != "" {
			m["triggerSource"] = *trigSrc
		}
		data, err := c.callTool("hs2_dev_test", m, "dev")
		if err != nil {
			return c.output(nil, err)
		}
		enc := json.NewEncoder(c.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(data)
		if *list {
			return 0
		}
		if v, ok := data["verdict"].(string); ok && v == "pass" {
			return 0
		}
		return 1
	}
	return c.output(nil, protocol.E("INVALID_ARGUMENT", "unknown dev subcommand", ""))
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }

func (m *multiFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			*m = append(*m, p)
		}
	}
	return nil
}

func (c *cliCtx) cmdNotify(args []string) int {
	if len(args) == 0 {
		_, _ = io.WriteString(c.stdout, subHelp("notify"))
		return 2
	}
	switch args[0] {
	case "history":
		fs := newFlagSet("notify history")
		limit := fs.Int("limit", 20, "")
		if err := fs.Parse(args[1:]); err != nil || *limit < 1 || *limit > 100 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "limit must be in [1,100]", ""))
		}
		return c.output(c.callTool("hs2_notify_history", map[string]any{"limit": *limit}, "notify"))
	case "test":
		fs := newFlagSet("notify test")
		title := fs.String("title", "hs2-pilot test notification", "")
		eid := fs.String("event-id", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", err.Error(), ""))
		}
		return c.output(c.callTool("hs2_notify_test", map[string]any{"title": *title, "eventId": *eid}, "notify"))
	case "event":
		return c.notifyEventHTTP(args[1:])
	case "module":
		return c.notifyModule(args[1:])
	}
	return c.output(nil, protocol.E("INVALID_ARGUMENT", "unknown notify subcommand", "see notify --help"))
}

func (c *cliCtx) notifyModule(args []string) int {
	if len(args) == 0 {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", "expected module export|load|unload", ""))
	}
	sub := args[0]
	fs := newFlagSet("notify module " + sub)
	dir := fs.String("dir", "", "")
	path := fs.String("path", "", "")
	force := fs.Bool("force", false, "")
	if err := fs.Parse(args[1:]); err != nil {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", err.Error(), ""))
	}
	cfg, err := config.Load(c.dir)
	if err != nil {
		return c.output(nil, protocol.E("CONFIG_MISSING", "run config init first", "hs2-pilot config init"))
	}
	if sub == "export" {
		if *dir == "" {
			*dir = filepath.Join(c.dir, "notify-module")
		}
		target := filepath.Join(*dir, "notify-module.js")
		if existing, rerr := os.ReadFile(target); rerr == nil && string(existing) != assets.NotifyModuleJS() && !*force {
			return c.output(nil, protocol.E("SKILL_MODIFIED", "existing notify-module.js differs; refusing to overwrite without --force", "move it aside or pass --force"))
		}
		if err := config.AtomicWrite(target, []byte(assets.NotifyModuleJS()), 0600); err != nil {
			return c.output(nil, err)
		}
		b, _ := json.Marshal(target)
		return c.output(map[string]any{
			"ok": true, "path": target,
			"initLine":        "require(" + string(b) + ").start()",
			"loadCommand":     "hs2-pilot notify module load --path " + target,
			"unloadCommand":   "hs2-pilot notify module unload --path " + target,
			"persistenceNote": "load/unload affect the current JS runtime; for persistence across HS2 reload add initLine to the dedicated config init.js",
		}, nil)
	}
	if *path == "" {
		*path = filepath.Join(c.dir, "notify-module", "notify-module.js")
	}
	absPath, _ := filepath.Abs(*path)
	if strings.ToLower(filepath.Ext(absPath)) != ".js" {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", "--path must be a .js module path", ""))
	}
	b, _ := json.Marshal(absPath)
	var expr string
	if sub == "load" {
		if fi, err := os.Stat(absPath); err != nil || fi.IsDir() {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "module file does not exist: "+absPath, "run hs2-pilot notify module export first"))
		}
		expr = "require(" + string(b) + ").start(); JSON.stringify({ok:typeof globalThis.__hs2PilotNotify === 'object', persistentAcrossReload:false})"
	} else if sub == "unload" {
		expr = "var r=(globalThis.__hs2PilotNotify ? globalThis.__hs2PilotNotify.stop() : false); JSON.stringify({ok:!!r, unbound:true})"
	} else {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", "unknown module subcommand", ""))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cfg.HS2Path, "--no-prompt")
	cmd.Stdin = strings.NewReader(expr + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return c.output(nil, protocol.E("HS2_IPC_FAILED", "hs2 module command failed: "+redactSnippet(string(out)), "run hs2-pilot doctor --json"))
	}
	res := lastJSONMap(string(out))
	if res == nil {
		res = map[string]any{"ok": true, "raw": strings.TrimSpace(string(out))}
	}
	res["path"] = absPath
	return c.output(res, nil)
}

func (c *cliCtx) notifyEventHTTP(args []string) int {
	fs := newFlagSet("notify event")
	eid := fs.String("event-id", "", "")
	project := fs.String("project", "", "")
	winID := fs.Int("window-id", 0, "")
	serverName := fs.String("server", "default", "")
	session := fs.String("session", "", "")
	window := fs.String("window", "", "")
	pane := fs.String("pane", "", "")
	clientName := fs.String("client", "", "")
	if err := fs.Parse(args); err != nil || *eid == "" || *project == "" || *winID <= 0 {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", "notify event requires --event-id, --project and --window-id", "see notify --help"))
	}
	payload := map[string]any{"eventId": *eid, "projectAlias": *project, "windowId": *winID}
	if *session != "" || *pane != "" {
		t := map[string]any{"server": *serverName, "session": *session, "window": *window, "pane": *pane}
		if *clientName != "" {
			t["client"] = *clientName
		}
		payload["tmux"] = t
	}
	body, _ := json.Marshal(payload)
	cfg, err := config.Load(c.dir)
	if err != nil {
		return c.output(nil, protocol.E("CONFIG_MISSING", err.Error(), "config init"))
	}
	tok, err := c.readToken("notify")
	if err != nil {
		return c.output(nil, err)
	}
	endpoint := strings.TrimSuffix(cfg.URL(), "/mcp") + "/v1/events"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return c.output(nil, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.HTTPClient(tok).Do(req)
	if err != nil {
		return c.output(nil, protocol.E("SERVICE_OFFLINE", err.Error(), "service install"))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if resp.StatusCode != http.StatusOK || m == nil || m["ok"] != true {
		code := "NOTIFY_EVENT_REJECTED"
		msg := "event rejected by service"
		if m != nil {
			if s, ok := m["code"].(string); ok {
				code = s
			}
			if s, ok := m["message"].(string); ok {
				msg = s
			}
		}
		return c.output(nil, protocol.E(code, msg, ""))
	}
	return c.output(m, nil)
}
