package doctor

import (
	"context"
	"os/exec"
	"time"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/client"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
	"hs2-pilot/internal/service"
)

type Item struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
	Next   string `json:"next"`
}

type Report struct {
	OK    bool   `json:"ok"`
	Items []Item `json:"items"`
}

func appRunning() bool {
	cmd := exec.Command("/usr/bin/pgrep", "-x", "Hammerspoon 2")
	return cmd.Run() == nil
}

func Run(dir string) Report {
	rep := Report{OK: true}
	add := func(name, status, code, reason, next string) {
		rep.Items = append(rep.Items, Item{Name: name, Status: status, Code: code, Reason: reason, Next: next})
		if status == "error" {
			rep.OK = false
		}
	}
	if issues := config.CheckPerms(dir); len(issues) > 0 {
		add("permissions", "error", "INSECURE_PERMISSIONS", issues[0], "chmod 0700 on config directory and 0600 on config/token files")
	} else {
		add("permissions", "ok", "OK", "config and credential file permissions are private", "")
	}

	cfg, err := config.Load(dir)
	if err != nil {
		add("config", "error", "CONFIG_MISSING", "config.json missing or unreadable: "+err.Error(), "hs2-pilot config init")
		st := service.StatusNow(dir)
		if st.Running {
			add("service", "ok", "OK", "service responding", "")
		} else {
			add("service", "error", "SERVICE_OFFLINE", "service offline and config missing", "hs2-pilot config init && hs2-pilot service install")
		}
		return rep
	}
	add("config", "ok", "OK", "config loaded from "+dir, "")

	hs2Path, herr := config.DiscoverHS2(cfg.HS2Path)
	if herr != nil {
		add("hs2_binary", "error", "HS2_PATH_INVALID", herr.Error(), "check config.json hs2Path; hs2-pilot config init never uses legacy hs")
	} else {
		add("hs2_binary", "ok", "OK", hs2Path, "")
	}

	running := appRunning()
	if !running {
		add("hs2_app", "error", "APP_NOT_RUNNING", "Hammerspoon 2 process is not running", "open -a 'Hammerspoon 2'")
	} else {
		add("hs2_app", "ok", "OK", "Hammerspoon 2 is running", "")
	}

	if running && herr == nil {
		b := bridge.New(hs2Path, embeddedJS(), embeddedBundleID())
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		data, berr := b.Call(ctx, "health", map[string]any{})
		cancel()
		if berr != nil {
			ce := &bridge.CallError{}
			if ok := asCallErr(berr, &ce); ok && ce.Code == "IPC_UNAVAILABLE" {
				add("ipc", "error", "IPC_DISABLED", "Hammerspoon 2 IPC broker is not connected: "+ce.Message, "ensure hs.ipc.start() is in init.js and run Reload Config (or hs2-pilot doctor after login item approval)")
			} else if ok {
				add("ipc", "error", ce.Code, ce.Message, ce.Recovery)
			} else {
				add("ipc", "unknown", "UNKNOWN", berr.Error(), "check hs2 --no-prompt manually")
			}
		} else {
			m, _ := data.(map[string]any)
			if m["ipcListening"] == true {
				add("ipc", "ok", "OK", "hs.ipc is listening and hs2 round-trip succeeded", "")
			} else {
				add("ipc", "unknown", "IPC_STATE_UNKNOWN", "hs2 round-trip worked but hs.ipc.isListening not true", "check HS2 console")
			}
			ax, axOK := m["accessibility"].(bool)
			if !axOK {
				add("accessibility", "unknown", "AX_UNKNOWN", "could not determine accessibility permission", "System Settings > Privacy & Security > Accessibility")
			} else if !ax {
				add("accessibility", "error", "AX_PERMISSION_MISSING", "Hammerspoon 2 lacks Accessibility permission", "System Settings > Privacy & Security > Accessibility: enable Hammerspoon 2 and restart it")
			} else {
				add("accessibility", "ok", "OK", "Accessibility permission granted to HS2", "")
			}
		}
	}

	st := service.StatusNow(dir)
	if !st.Running {
		add("service", "error", "SERVICE_OFFLINE", st.Message, "hs2-pilot service install")
	} else {
		add("service", "ok", "OK", "service online at "+st.URL, "")
		tok, terr := config.ReadTokenFile(config.TokenFilePath(dir, "inspect"))
		if terr != nil {
			tok, terr = config.ReadTokenFile(config.TokenFilePath(dir, "layout"))
		}
		if terr != nil {
			add("service_auth", "unknown", "TOKEN_FILE_MISSING", "service online but local inspect token file missing", "hs2-pilot config init")
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			res, cerr := client.CallTool(ctx, cfg, tok, "hs2_health", map[string]any{})
			cancel()
			if cerr != nil {
				ce, ok := cerr.(*protocol.CodedError)
				if ok {
					add("service_auth", "error", ce.Code, ce.Message, ce.Recovery)
				} else {
					add("service_auth", "unknown", "UNKNOWN", cerr.Error(), "")
				}
			} else {
				serverPath, _ := res["hs2Path"].(string)
				if serverPath != cfg.HS2Path {
					add("service_consistency", "error", "HS2_PATH_MISMATCH", "server uses "+serverPath+" while config has "+cfg.HS2Path, "restart service to apply config.json")
				} else {
					add("service_consistency", "ok", "OK", "server uses expected hs2Path and token authenticates", "")
				}
			}
		}
	}
	return rep
}
