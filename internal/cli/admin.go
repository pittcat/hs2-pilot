package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"hs2-pilot/internal/apiindex"
	"hs2-pilot/internal/assets"
	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/daemon"
	"hs2-pilot/internal/devcfg"
	"hs2-pilot/internal/doctor"
	"hs2-pilot/internal/notify"
	"hs2-pilot/internal/protocol"
	"hs2-pilot/internal/server"
	"hs2-pilot/internal/service"
)

func (c *cliCtx) cmdDoctor(args []string) int {
	fs := newFlagSet("doctor")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", "doctor takes no positional arguments", ""))
	}
	rep := doctor.Run(c.dir)
	if c.gopts.jsonOut {
		enc := json.NewEncoder(c.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		for _, it := range rep.Items {
			_, _ = fmt.Fprintf(c.stdout, "[%-5s] %-20s %s (%s)\n", it.Status, it.Name, it.Reason, it.Code)
			if it.Next != "" {
				_, _ = fmt.Fprintf(c.stdout, "        next: %s\n", it.Next)
			}
		}
	}
	if rep.OK {
		return 0
	}
	return 1
}

func (c *cliCtx) cmdConfig(args []string) int {
	if len(args) == 0 {
		_, _ = io.WriteString(c.stdout, configHelp)
		return 2
	}
	sub := args[0]
	switch sub {
	case "init":
		cfg, _, err := config.Init(c.dir)
		if err != nil {
			return c.output(nil, err)
		}
		return c.output(map[string]any{
			"ok": true, "dir": c.dir, "configPath": filepath.Join(c.dir, "config.json"),
			"hs2Path": cfg.HS2Path, "layoutEnabled": cfg.LayoutEnabled,
			"credentials":   []string{"inspect", "layout", "titles"},
			"credentialDir": filepath.Join(c.dir, "credentials"),
			"note":          "config and credentials preserved; run service install to start",
		}, nil)
	case "show":
		cfg, err := config.Load(c.dir)
		if err != nil {
			return c.output(nil, protocol.E("CONFIG_MISSING", err.Error(), "hs2-pilot config init"))
		}
		cf, _ := config.LoadCredentials(c.dir)
		type pubCred struct {
			Name   string   `json:"name"`
			Scopes []string `json:"scopes"`
			File   string   `json:"file"`
		}
		var creds []pubCred
		for _, t := range cf.Tokens {
			creds = append(creds, pubCred{t.Name, t.Scopes, config.TokenFilePath(c.dir, t.Name)})
		}
		raw, _ := json.Marshal(cfg)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		m["credentials"] = creds
		m["directory"] = c.dir
		return c.output(m, nil)
	case "set":
		cfg, err := config.Load(c.dir)
		if err != nil {
			return c.output(nil, protocol.E("CONFIG_MISSING", "run config init first", "hs2-pilot config init"))
		}
		fs := newFlagSet("config set")
		lay := fs.Bool("layout-enabled", cfg.LayoutEnabled, "")
		dev := fs.Bool("dev-enabled", cfg.DevEnabled, "")
		ntf := fs.Bool("notify-enabled", cfg.NotifyEnabled, "")
		prev := fs.Bool("preview-enabled", cfg.PreviewEnabled, "")
		hs2p := fs.String("hs2-path", "", "")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "invalid config set flags", "see config --help"))
		}
		set := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
		if set["layout-enabled"] {
			cfg.LayoutEnabled = *lay
		}
		if set["dev-enabled"] {
			cfg.DevEnabled = *dev
		}
		if set["notify-enabled"] {
			cfg.NotifyEnabled = *ntf
		}
		if set["preview-enabled"] {
			cfg.PreviewEnabled = *prev
		}
		if set["hs2-path"] {
			p, derr := config.DiscoverHS2(*hs2p)
			if derr != nil {
				return c.output(nil, protocol.E("INVALID_ARGUMENT", derr.Error(), "provide the absolute path to a working hs2 binary"))
			}
			cfg.HS2Path = p
		}
		if len(set) == 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "no fields specified", "example: config set --layout-enabled=true"))
		}
		if err := config.Save(c.dir, cfg); err != nil {
			return c.output(nil, err)
		}
		return c.output(map[string]any{"ok": true, "saved": true, "restartRequired": true, "next": "hs2-pilot service restart"}, nil)
	}
	_, _ = io.WriteString(c.stdout, configHelp)
	return 2
}

func (c *cliCtx) cmdToken(args []string) int {
	if len(args) == 0 {
		_, _ = io.WriteString(c.stdout, subHelp("token"))
		return 2
	}
	switch args[0] {
	case "create":
		fs := newFlagSet("token create")
		name := fs.String("name", "", "")
		scopes := fs.String("scopes", "inspect", "")
		force := fs.Bool("force", false, "")
		if err := fs.Parse(args[1:]); err != nil || *name == "" {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "token create requires --name and --scopes", "see token --help"))
		}
		var list []string
		for _, s := range strings.Split(*scopes, ",") {
			if t := strings.TrimSpace(s); t != "" {
				list = append(list, t)
			}
		}
		_, err := config.CreateToken(c.dir, *name, list, *force)
		if err != nil {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", err.Error(), ""))
		}
		return c.output(map[string]any{"ok": true, "name": *name, "scopes": list, "tokenFile": config.TokenFilePath(c.dir, *name), "note": "raw token written only to 0600 token file"}, nil)
	case "list":
		cf, err := config.LoadCredentials(c.dir)
		if err != nil {
			return c.output(nil, err)
		}
		type item struct {
			Name   string   `json:"name"`
			Scopes []string `json:"scopes"`
			File   string   `json:"file"`
		}
		out := []item{}
		for _, t := range cf.Tokens {
			out = append(out, item{t.Name, t.Scopes, config.TokenFilePath(c.dir, t.Name)})
		}
		return c.output(map[string]any{"ok": true, "credentials": out}, nil)
	}
	return c.output(nil, protocol.E("INVALID_ARGUMENT", "unknown token subcommand", ""))
}

func (c *cliCtx) cmdService(args []string) int {
	if len(args) == 0 {
		_, _ = io.WriteString(c.stdout, serviceHelp)
		return 2
	}
	sub := args[0]
	switch sub {
	case "run":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		err := daemon.Run(ctx, c.dir, mustLoadConfig(c.dir), daemon.Options{SetupApp: setupAppComponents})
		if err != nil {
			code := "SERVICE_RUN_FAILED"
			if strings.Contains(err.Error(), "holds the lock") {
				code = "ALREADY_RUNNING"
			} else if strings.Contains(err.Error(), "listen on") {
				code = "PORT_CONFLICT"
			}
			return c.output(nil, protocol.E(code, err.Error(), "run hs2-pilot service status or doctor --json"))
		}
		return 0
	case "install":
		st, err := service.Install(c.dir)
		return c.serviceOut(st, err, false)
	case "start":
		st, err := service.Start(c.dir)
		return c.serviceOut(st, err, false)
	case "status":
		st := service.StatusNow(c.dir)
		return c.serviceOut(st, nil, true)
	case "stop":
		st, err := service.Stop(c.dir)
		return c.serviceOut(st, err, false)
	case "restart":
		if _, err := service.Stop(c.dir); err != nil {
			return c.serviceOut(stNow(c.dir), err, false)
		}
		st, err := service.Start(c.dir)
		return c.serviceOut(st, err, false)
	case "uninstall":
		st, err := service.Uninstall(c.dir)
		return c.serviceOut(st, err, false)
	}
	_, _ = io.WriteString(c.stdout, serviceHelp)
	return 2
}

func stNow(dir string) service.Status { return service.StatusNow(dir) }

func mustLoadConfig(dir string) config.Config {
	cfg, err := config.Load(dir)
	if err != nil {
		return config.Config{ListenAddr: config.DefaultListenAddr}
	}
	return cfg
}

func (c *cliCtx) serviceOut(st service.Status, err error, statusMode bool) int {
	if err != nil {
		return c.output(nil, protocol.E("SERVICE_ERROR", err.Error(), st.Message))
	}
	if c.gopts.jsonOut {
		enc := json.NewEncoder(c.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
	} else if st.Running {
		_, _ = fmt.Fprintf(c.stdout, "hs2-pilot service online at %s\n", st.URL)
	} else {
		_, _ = fmt.Fprintf(c.stdout, "hs2-pilot service offline (%s)\n", st.Message)
	}
	if statusMode && !st.Running {
		return 1
	}
	return 0
}

func setupAppComponents(app *server.App, b *bridge.Bridge) {
	cfg := app.Config
	apiPath := cfg.APIIndexPath
	if apiPath == "" {
		apiPath = filepath.Join(app.Dir, "api-index.json")
	}
	app.API = &apiindex.Reader{Path: apiPath}
	if cfg.DevTestConfigDir != "" {
		app.Dev = &devcfg.Manager{Cfg: cfg, Caller: b, Dir: app.Dir, BundleID: app.Bridge.BundleID, Version: server.AppVersion}
	}
	submit := func(ctx context.Context, fn func(context.Context) (any, error)) (any, error) {
		return app.Queue.Submit(ctx, fn)
	}
	nm, err := notify.NewManager(app.Dir, cfg, b, submit)
	if err == nil {
		app.Notify = nm
		app.EventHandler = nm
		app.ClickHandler = http.HandlerFunc(nm.HandleClickHTTP)
	}
}

func (c *cliCtx) cmdMCP(args []string) int {
	if len(args) == 0 || args[0] != "config" {
		_, _ = io.WriteString(c.stdout, mcpConfigHelp)
		return 2
	}
	fs := newFlagSet("mcp config")
	cred := fs.String("credential", "inspect", "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return c.output(nil, protocol.E("INVALID_ARGUMENT", "mcp config only accepts optional --credential <name>", ""))
	}
	if _, err := os.Stat(config.TokenFilePath(c.dir, *cred)); err != nil {
		return c.output(nil, protocol.E("TOKEN_FILE_MISSING", "credential token file not found: "+*cred, "run hs2-pilot config init first"))
	}
	cfg := config.LoadOrDefault(c.dir)
	tokenFile := config.TokenFilePath(c.dir, *cred)
	mcpServers := map[string]any{
		"hs2-pilot": map[string]any{
			"type": "http", "url": cfg.URL(),
			"headers": map[string]any{"Authorization": "Bearer ${HS2_PILOT_TOKEN}"},
		},
	}
	return c.output(map[string]any{
		"ok": true, "transport": "streamable-http", "url": cfg.URL(),
		"auth": map[string]any{
			"type": "bearer", "env": "HS2_PILOT_TOKEN", "credential": *cred, "tokenFile": tokenFile,
			"header": "Authorization: Bearer <token from file>",
		},
		"tokenFile": tokenFile, "credential": *cred,
		"shellInit":  fmt.Sprintf("export HS2_PILOT_TOKEN=\"$(cat '%s')\"", tokenFile),
		"mcpServers": mcpServers,
		"codexTOML":  fmt.Sprintf("[mcp_servers.hs2-pilot]\nurl = %q\nbearer_token_env_var = \"HS2_PILOT_TOKEN\"\n", cfg.URL()),
		"verify":     map[string]any{"tool": "hs2_health", "cliCommand": "hs2-pilot health --json --token-file " + tokenFile},
		"testedClients": []map[string]any{
			{"name": "OpenAI Codex CLI", "configFormat": "TOML [mcp_servers.hs2-pilot] with url and bearer_token_env_var", "reload": "restart codex session, then tools/list and hs2_health"},
			{"name": "modelcontextprotocol/go-sdk", "version": "v1.9.1", "configFormat": "StreamableClientTransport with HTTPClient setting Authorization Bearer header"},
		},
		"note": "mcpServers JSON is a generic snippet, not every client's native file format; never put real tokens in URLs or repo configs.",
	}, nil)
}

func (c *cliCtx) cmdSkill(args []string) int {
	if len(args) == 0 {
		_, _ = io.WriteString(c.stdout, subHelp("skill"))
		return 2
	}
	switch args[0] {
	case "show":
		_, _ = io.WriteString(c.stdout, assets.Skill())
		return 0
	case "install":
		fs := newFlagSet("skill install")
		dir := fs.String("dir", "", "")
		if err := fs.Parse(args[1:]); err != nil || *dir == "" || fs.NArg() > 0 {
			return c.output(nil, protocol.E("INVALID_ARGUMENT", "skill install requires --dir <parent directory>", ""))
		}
		targetDir := filepath.Join(*dir, "hs2-pilot")
		target := filepath.Join(targetDir, "SKILL.md")
		if fi, err := os.Lstat(target); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return c.output(nil, protocol.E("SKILL_MODIFIED", "target SKILL.md is a symlink; refusing to touch it", "inspect target manually"))
			}
			old, rerr := os.ReadFile(target)
			if rerr != nil {
				return c.output(nil, rerr)
			}
			embedded := assets.Skill()
			if string(old) != embedded {
				diff := briefDiff(string(old), embedded)
				return c.output(nil, &protocol.CodedError{
					Code: "SKILL_MODIFIED", Message: "existing SKILL.md differs from embedded version; stopped without overwriting: " + target,
					Data: map[string]any{"path": target, "diffSummary": diff, "recovery": "move or merge the existing file manually, then rerun skill install"},
				})
			}
			return c.output(map[string]any{"ok": true, "path": target, "alreadyInstalled": true}, nil)
		}
		if err := config.AtomicWrite(target, []byte(assets.Skill()), 0644); err != nil {
			return c.output(nil, err)
		}
		return c.output(map[string]any{"ok": true, "path": target, "installed": true}, nil)
	}
	return c.output(nil, protocol.E("INVALID_ARGUMENT", "unknown skill subcommand", ""))
}

func briefDiff(oldS, newS string) string {
	oldLines := strings.Split(oldS, "\n")
	newLines := strings.Split(newS, "\n")
	var first []string
	n := len(oldLines)
	if len(newLines) < n {
		n = len(newLines)
	}
	for i := 0; i < n && len(first) < 3; i++ {
		if oldLines[i] != newLines[i] {
			first = append(first, fmt.Sprintf("line %d: existing=%q embedded=%q", i+1, trunc(oldLines[i], 60), trunc(newLines[i], 60)))
		}
	}
	return fmt.Sprintf("existing %d lines vs embedded %d lines; %s", len(oldLines), len(newLines), strings.Join(first, "; "))
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
