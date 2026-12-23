package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"hs2-pilot/internal/client"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

type globalOpts struct {
	dir       string
	tokenFile string
	jsonOut   bool
}

type cliCtx struct {
	dir    string
	gopts  globalOpts
	stdout io.Writer
	stderr io.Writer
}

func extractGlobals(args []string) ([]string, globalOpts) {
	var out []string
	var g globalOpts
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--config-dir" && i+1 < len(args):
			i++
			g.dir = args[i]
		case strings.HasPrefix(a, "--config-dir="):
			g.dir = strings.TrimPrefix(a, "--config-dir=")
		case a == "--token-file" && i+1 < len(args):
			i++
			g.tokenFile = args[i]
		case strings.HasPrefix(a, "--token-file="):
			g.tokenFile = strings.TrimPrefix(a, "--token-file=")
		case a == "--json" || a == "--json=true":
			g.jsonOut = true
		case a == "--json=false":
			g.jsonOut = false
		default:
			out = append(out, a)
		}
	}
	return out, g
}

func Main(args []string, stdout, stderr io.Writer) int {
	clean, g := extractGlobals(args)
	if len(clean) == 0 || clean[0] == "help" || clean[0] == "--help" || clean[0] == "-h" {
		_, _ = io.WriteString(stdout, mainHelp)
		return 0
	}
	dir := g.dir
	if dir == "" {
		var err error
		dir, err = config.DefaultDir()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "cannot resolve config dir: %v\n", err)
			return 1
		}
	}
	absDir, err := filepath.Abs(dir)
	if err == nil {
		dir = absDir
	}
	c := &cliCtx{dir: dir, gopts: g, stdout: stdout, stderr: stderr}
	cmd := clean[0]
	rest := clean[1:]
	if wantsHelp(rest) && cmd != "help" {
		_, _ = io.WriteString(stdout, subHelp(cmd))
		return 0
	}

	switch cmd {
	case "doctor":
		return c.cmdDoctor(rest)
	case "config":
		return c.cmdConfig(rest)
	case "token":
		return c.cmdToken(rest)
	case "service":
		return c.cmdService(rest)
	case "mcp":
		return c.cmdMCP(rest)
	case "skill":
		return c.cmdSkill(rest)
	case "health":
		return c.callAndPrint(rest, "health", "hs2_health", map[string]any{}, "inspect")
	case "window":
		return c.cmdWindow(rest)
	case "screen":
		return c.cmdScreen(rest)
	case "layout":
		return c.cmdLayout(rest)
	case "api":
		return c.cmdAPI(rest)
	case "dev":
		return c.cmdDev(rest)
	case "notify":
		return c.cmdNotify(rest)
	}
	_, _ = fmt.Fprintf(stderr, "unknown command %q; run hs2-pilot --help\n", cmd)
	return 2
}

func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "--help" || a == "-h" || a == "help" {
			return true
		}
	}
	return false
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func (c *cliCtx) output(data map[string]any, err error) int {
	if err == nil {
		if data == nil {
			data = map[string]any{"ok": true}
		}
		enc := json.NewEncoder(c.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(data)
		return 0
	}
	code, msg, rec, details := classifyErr(err)
	if c.gopts.jsonOut {
		m := map[string]any{"ok": false, "code": code, "message": msg}
		if rec != "" {
			m["recovery"] = rec
		}
		if details != nil {
			m["details"] = details
		}
		enc := json.NewEncoder(c.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(m)
	} else {
		_, _ = fmt.Fprintf(c.stderr, "%s: %s\n", code, msg)
		if rec != "" {
			_, _ = fmt.Fprintf(c.stderr, "next: %s\n", rec)
		}
	}
	if code == "INVALID_ARGUMENT" || code == "INVALID_REQUEST" {
		return 2
	}
	return 1
}

func classifyErr(err error) (code, msg, rec string, details map[string]any) {
	var ce *protocol.CodedError
	if errors.As(err, &ce) {
		return ce.Code, ce.Message, ce.Recovery, ce.Data
	}
	return "INTERNAL_ERROR", err.Error(), "", nil
}

func (c *cliCtx) callTool(tool string, args map[string]any, defaultCred string) (map[string]any, error) {
	cfg, err := config.Load(c.dir)
	if err != nil {
		return nil, protocol.E("CONFIG_MISSING", "config not initialized at "+c.dir, "hs2-pilot config init")
	}
	tok, err := c.readToken(defaultCred)
	if err != nil {
		return nil, err
	}
	return client.CallTool(context.Background(), cfg, tok, tool, args)
}

func (c *cliCtx) readToken(defaultCred string) (string, error) {
	if c.gopts.tokenFile != "" {
		return config.ReadTokenFile(c.gopts.tokenFile)
	}
	if t := os.Getenv("HS2_PILOT_TOKEN"); t != "" {
		return strings.TrimSpace(t), nil
	}
	if tf := os.Getenv("HS2_PILOT_TOKEN_FILE"); tf != "" {
		return config.ReadTokenFile(tf)
	}
	p := config.TokenFilePath(c.dir, defaultCred)
	t, err := config.ReadTokenFile(p)
	if err != nil {
		return "", protocol.E("TOKEN_FILE_MISSING", "cannot read local token file "+p+": "+err.Error(), "run hs2-pilot config init or token create, or pass --token-file")
	}
	return t, nil
}

func (c *cliCtx) callAndPrint(args []string, label, tool string, params map[string]any, cred string) int {
	fs := newFlagSet(label)
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", "unexpected arguments for "+label, "run hs2-pilot "+label+" --help"))
	}
	data, err := c.callTool(tool, params, cred)
	return c.output(data, err)
}

func splitCommaInts(s string) ([]int, error) {
	parts := strings.Split(s, ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		var n int
		if _, err := fmt.Sscanf(p, "%d", &n); err != nil || fmt.Sprint(n) != p {
			return nil, fmt.Errorf("invalid integer %q", p)
		}
		out = append(out, n)
	}
	return out, nil
}

func (c *cliCtx) cmdWindow(args []string) int {
	if len(args) == 0 {
		_, _ = io.WriteString(c.stdout, subHelp("window"))
		return 2
	}
	sub := args[0]
	fs := newFlagSet("window " + sub)
	pid := fs.Int("pid", 0, "")
	title := fs.Bool("include-title", false, "")
	if err := fs.Parse(args[1:]); err != nil {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", err.Error(), "see window --help"))
	}
	switch sub {
	case "list":
		m := map[string]any{}
		if *pid != 0 {
			if *pid <= 0 {
				return c.output(nil, protocol.E("INVALID_ARGUMENT", "pid must be positive", ""))
			}
			m["pid"] = *pid
		}
		if *title {
			m["includeTitle"] = true
		}
		return c.output(c.callTool("hs2_window_list", m, "inspect"))
	case "focused":
		return c.callAndPrint(nil, "window focused", "hs2_window_focused", map[string]any{}, "inspect")
	}
	return c.output(nil, protocol.E("INVALID_ARGUMENT", "unknown window subcommand", "see window --help"))
}

func (c *cliCtx) cmdScreen(args []string) int {
	if len(args) == 0 || args[0] != "list" {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", "expected: screen list", ""))
	}
	return c.callAndPrint(args[1:], "screen list", "hs2_screen_list", map[string]any{}, "inspect")
}

func (c *cliCtx) cmdLayout(args []string) int {
	if len(args) == 0 {
		_, _ = io.WriteString(c.stdout, subHelp("layout"))
		return 2
	}
	sub := args[0]
	switch sub {
	case "save":
		fs := newFlagSet("layout save")
		ids := fs.String("window-ids", "", "")
		snap := fs.String("snapshot-id", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", err.Error(), ""))
		}
		parsed, err := splitCommaInts(*ids)
		if err != nil || len(parsed) < 1 || len(parsed) > 2 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "--window-ids must list 1 or 2 comma-separated integer IDs", "example: --window-ids 101,205"))
		}
		m := map[string]any{"windowIds": parsed}
		if *snap != "" {
			m["snapshotId"] = *snap
		}
		return c.output(c.callTool("hs2_layout_save", m, "layout"))
	case "split":
		fs := newFlagSet("layout split")
		left := fs.Int("left", 0, "")
		right := fs.Int("right", 0, "")
		ratio := fs.Float64("ratio", 0.55, "")
		snap := fs.String("snapshot-id", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", err.Error(), ""))
		}
		if *left <= 0 || *right <= 0 || *left == *right || *snap == "" || *ratio < 0.3 || *ratio > 0.7 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "require distinct positive --left/--right, --snapshot-id, and --ratio in [0.3,0.7]", ""))
		}
		m := map[string]any{"leftId": *left, "rightId": *right, "ratio": *ratio, "snapshotId": *snap}
		return c.output(c.callTool("hs2_layout_split", m, "layout"))
	case "restore":
		fs := newFlagSet("layout restore")
		snap := fs.String("snapshot-id", "", "")
		dry := fs.Bool("dry-run", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", err.Error(), ""))
		}
		if *snap == "" {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "--snapshot-id is required", ""))
		}
		m := map[string]any{"snapshotId": *snap}
		if *dry {
			m["dryRun"] = true
		}
		return c.output(c.callTool("hs2_layout_restore", m, "layout"))
	case "preview":
		fs := newFlagSet("layout preview")
		action := fs.String("action", "status", "")
		uri := fs.String("uri", "", "")
		sourceTty := fs.String("source-tty", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", err.Error(), ""))
		}
		m := map[string]any{"action": *action}
		if *uri != "" {
			m["uri"] = *uri
		}
		if *sourceTty != "" {
			m["sourceTty"] = *sourceTty
		}
		return c.output(c.callTool("hs2_layout_preview", m, "layout"))
	}
	return c.output(nil, protocol.E("INVALID_ARGUMENT", "unknown layout subcommand", "see layout --help"))
}
