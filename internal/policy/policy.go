package policy

const (
	ScopeInspect = "inspect"
	ScopeTitles  = "titles"
	ScopeLayout  = "layout"
	ScopeDev     = "dev"
	ScopeNotify  = "notify"
)

type Principal struct {
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

func (p Principal) Has(scope string) bool {
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

var toolScope = map[string]string{
	"hs2_health":            ScopeInspect,
	"hs2_window_list":       ScopeInspect,
	"hs2_window_focused":    ScopeInspect,
	"hs2_screen_list":       ScopeInspect,
	"hs2_layout_save":       ScopeLayout,
	"hs2_layout_split":      ScopeLayout,
	"hs2_layout_restore":    ScopeLayout,
	"hs2_layout_preview":    ScopeLayout,
	"hs2_api_search":        ScopeInspect,
	"hs2_api_inspect":       ScopeInspect,
	"hs2_capabilities":      ScopeInspect,
	"hs2_config_status":     ScopeInspect,
	"hs2_config_reload":     ScopeDev,
	"hs2_dev_build":         ScopeDev,
	"hs2_dev_diagnose":      ScopeDev,
	"hs2_dev_debug_export":  ScopeDev,
	"hs2_runtime_inventory": ScopeDev,
	"hs2_event_tail":        ScopeDev,
	"hs2_dev_versions":      ScopeDev,
	"hs2_dev_rollback":      ScopeDev,
	"hs2_dev_scaffold":      ScopeDev,
	"hs2_dev_test":          ScopeDev,
	"hs2_diagnostics_tail":  ScopeDev,
	"hs2_notify_history":    ScopeNotify,
	"hs2_notify_test":       ScopeNotify,
}

func AllowedTools(p Principal) []string {
	var out []string
	for name := range toolScope {
		if p.Has(toolScope[name]) {
			out = append(out, name)
		}
	}
	return out
}

func CanCall(p Principal, tool string) bool {
	s, ok := toolScope[tool]
	return ok && p.Has(s)
}

func RequiredScope(tool string) (string, bool) {
	s, ok := toolScope[tool]
	return s, ok
}
