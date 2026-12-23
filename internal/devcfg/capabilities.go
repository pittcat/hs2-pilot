package devcfg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"hs2-pilot/internal/assets"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

var (
	templatesOnce sync.Once
	templatesData struct {
		DTSVersion string                    `json:"dtsVersion"`
		DTSSha256  string                    `json:"dtsSha256"`
		Templates  map[string]map[string]any `json:"templates"`
	}
)

func loadTemplates() struct {
	DTSVersion string                    `json:"dtsVersion"`
	DTSSha256  string                    `json:"dtsSha256"`
	Templates  map[string]map[string]any `json:"templates"`
} {
	templatesOnce.Do(func() {
		if err := json.Unmarshal(assets.TemplatesJSON(), &templatesData); err != nil {
			templatesData = struct {
				DTSVersion string                    `json:"dtsVersion"`
				DTSSha256  string                    `json:"dtsSha256"`
				Templates  map[string]map[string]any `json:"templates"`
			}{Templates: map[string]map[string]any{}}
		}
	})
	return templatesData
}

func TemplateNames() []string {
	data := loadTemplates()
	names := make([]string, 0, len(data.Templates))
	for _, n := range []string{"hotkey-focus", "split-layout", "application-watcher", "window-watcher", "timer"} {
		if _, ok := data.Templates[n]; ok {
			names = append(names, n)
		}
	}
	return names
}

func localDtsHash(cfg config.Config) (path string, hash string, ok bool) {
	cands := []string{"/Applications/Hammerspoon 2.app/Contents/Resources/hammerspoon.d.ts"}
	if cfg.APIIndexPath != "" {
		if b, err := os.ReadFile(cfg.APIIndexPath); err == nil {
			var idx struct {
				DTSPath string `json:"dtsPath"`
			}
			if json.Unmarshal(b, &idx) == nil && idx.DTSPath != "" {
				cands = append([]string{idx.DTSPath}, cands...)
			}
		}
	}
	for _, p := range cands {
		b, err := os.ReadFile(p)
		if err == nil {
			sum := sha256.Sum256(b)
			return p, hex.EncodeToString(sum[:]), true
		}
	}
	return "", "", false
}

func templateWithStatus(cfg config.Config, name string) (map[string]any, error) {
	data := loadTemplates()
	raw, ok := data.Templates[name]
	if !ok {
		return nil, protocol.E("INVALID_ARGUMENT", "unknown template name: "+name, "valid templates: "+strings.Join(TemplateNames(), ", "))
	}
	out := make(map[string]any, len(raw)+4)
	for k, v := range raw {
		out[k] = v
	}
	tplSha := asString(out["dtsSha256"])
	_, localSha, checked := localDtsHash(cfg)
	stale := false
	reason := ""
	if checked {
		if tplSha != localSha {
			stale = true
			reason = "template was verified against a different hammerspoon.d.ts digest than the local HS2 declaration file"
		}
	} else {
		reason = "local hammerspoon.d.ts not readable; staleness could not be verified locally"
	}
	out["stale"] = stale
	out["staleReason"] = reason
	out["localDtsChecked"] = checked
	return out, nil
}

func TemplateByNameForConfig(cfg config.Config, name string) (map[string]any, error) {
	return templateWithStatus(cfg, name)
}

func ListTemplatesForConfig(cfg config.Config) map[string]any {
	data := loadTemplates()
	items := []map[string]any{}
	uris := []string{}
	for _, name := range TemplateNames() {
		full, err := templateWithStatus(cfg, name)
		if err != nil {
			continue
		}
		uris = append(uris, asString(full["uri"]))
		items = append(items, map[string]any{
			"name": full["name"], "uri": full["uri"], "title": full["title"], "purpose": full["purpose"],
			"apis": full["apis"], "scenario": full["scenario"], "dtsVersion": full["dtsVersion"],
			"stale": full["stale"], "localDtsChecked": full["localDtsChecked"],
		})
	}
	return map[string]any{
		"dtsVersion": data.DTSVersion, "dtsSha256": data.DTSSha256, "items": items, "count": len(items), "resourceURIs": uris,
		"mcpResourceScheme": "hs2://templates/<name>",
	}
}

func BuildCapabilities(ctx context.Context, cfg config.Config, stateDir, bundleID string) map[string]any {
	if bundleID == "" {
		if m, err := assets.ManifestInfo(); err == nil {
			bundleID = m.BundleID
		}
	}
	dtsVersion := ""
	if m, err := assets.ManifestInfo(); err == nil {
		dtsVersion = m.DTSVersion
	}

	hs2Version := ""
	hs2VersionErr := ""
	if cfg.HS2Path != "" {
		vctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		cmd := exec.CommandContext(vctx, cfg.HS2Path, "--version")
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil {
			hs2Version = strings.TrimSpace(string(out))
		} else {
			hs2VersionErr = redact(err.Error())
		}
	} else {
		hs2VersionErr = "hs2Path is not configured"
	}

	// Build tool read-only availability checks.
	nodePath := cfg.DevNodePath
	nodeFound := false
	if nodePath != "" {
		if fi, err := os.Stat(nodePath); err == nil && fi.Mode().IsRegular() && fi.Mode()&0111 != 0 {
			nodeFound = true
		}
	} else if p, err := exec.LookPath("node"); err == nil && p != "" {
		nodePath = p
		nodeFound = true
	}
	toolsDir := cfg.DevToolsDir
	buildScriptFound := false
	tsFound := false
	esbuildFound := false
	if toolsDir != "" {
		if fi, err := os.Stat(filepath.Join(toolsDir, "build-config.mjs")); err == nil && fi.Mode().IsRegular() {
			buildScriptFound = true
		}
		nm := filepath.Join(filepath.Dir(toolsDir), "node_modules")
		if fi, err := os.Stat(filepath.Join(nm, "typescript", "package.json")); err == nil && fi.Mode().IsRegular() {
			tsFound = true
		}
		if fi, err := os.Stat(filepath.Join(nm, "esbuild", "package.json")); err == nil && fi.Mode().IsRegular() {
			esbuildFound = true
		}
	}
	buildAvail := nodeFound && buildScriptFound && tsFound && esbuildFound

	// API index staleness.
	apiIndexPath := cfg.APIIndexPath
	if apiIndexPath == "" && stateDir != "" {
		apiIndexPath = filepath.Join(stateDir, "api-index.json")
	}
	apiIdxInfo := map[string]any{"present": false, "stale": true}
	if b, err := os.ReadFile(apiIndexPath); err == nil {
		var idx struct {
			Version     int    `json:"version"`
			DTSPath     string `json:"dtsPath"`
			DTSSha256   string `json:"dtsSha256"`
			SymbolCount int    `json:"symbolCount"`
			GeneratedAt string `json:"generatedAt"`
		}
		if json.Unmarshal(b, &idx) == nil {
			stale := true
			staleReason := ""
			if fb, ferr := os.ReadFile(idx.DTSPath); ferr == nil {
				sum := sha256.Sum256(fb)
				stale = hex.EncodeToString(sum[:]) != idx.DTSSha256
				if stale {
					staleReason = "hammerspoon.d.ts digest changed since index was generated"
				}
			} else {
				staleReason = "indexed declaration file moved or unreadable"
			}
			apiIdxInfo = map[string]any{
				"present": true, "version": idx.Version, "dtsSha256": idx.DTSSha256,
				"symbolCount": idx.SymbolCount, "stale": stale, "staleReason": staleReason, "generatedAt": idx.GeneratedAt,
			}
		} else {
			apiIdxInfo = map[string]any{"present": true, "stale": true, "staleReason": "api-index.json is malformed"}
		}
	}

	templateList := []map[string]any{}
	for _, name := range TemplateNames() {
		full, err := templateWithStatus(cfg, name)
		if err != nil {
			continue
		}
		templateList = append(templateList, map[string]any{
			"name": name, "uri": full["uri"], "dtsVersion": full["dtsVersion"], "stale": full["stale"],
		})
	}
	_, localDtsSHA, localDtsOK := localDtsHash(cfg)
	data := loadTemplates()

	return map[string]any{
		"hs2Version": hs2Version,
		"bundleId":   bundleID,
		"dtsVersion": dtsVersion,
		"dtsSha256":  data.DTSSha256,
		"apiIndex":   apiIdxInfo,
		"dev": map[string]any{
			"enabled": cfg.DevEnabled, "configured": cfg.DevTestConfigDir != "",
			"projectConfigured": cfg.DevProjectDir != "", "candidateConfigured": cfg.DevCandidatePath != "",
		},
		"buildTool": map[string]any{
			"available": buildAvail, "nodeFound": nodeFound, "buildScriptFound": buildScriptFound,
			"typescriptFound": tsFound, "esbuildFound": esbuildFound,
		},
		"features": map[string]any{
			"layoutEnabled": cfg.LayoutEnabled, "devEnabled": cfg.DevEnabled,
			"notifyEnabled": cfg.NotifyEnabled, "previewEnabled": cfg.PreviewEnabled,
		},
		"templates": templateList,
		"diagnostics": map[string]any{
			"cursorModel": "runtimeId:seq", "unhandledAsyncErrors": "unavailable", "consoleCapture": "opt-in",
			"callbackErrorCapture": "SDK/bootstrap wrapCallback sync and observable Promise rejection",
			"sourceMaps":           "generated per candidate and versioned",
			"ringBufferMaxEvents":  200, "ringSoftBytes": 256 * 1024,
		},
		"sdk": map[string]any{
			"coverage": "instrumented resources only",
			"methods":  []string{"register", "markTriggered", "emit", "stop"},
		},
		"localDtsSha256": localDtsSHA, "localDtsReadable": localDtsOK, "hs2VersionError": hs2VersionErr,
	}
}

func ScaffoldTarget(cfg config.Config, templateName, target string) (map[string]any, error) {
	tpl, err := templateWithStatus(cfg, templateName)
	if err != nil {
		return nil, err
	}
	projDir := cfg.DevProjectDir
	if projDir == "" || !filepath.IsAbs(projDir) || filepath.Clean(projDir) == "/" {
		return nil, protocol.E("INVALID_CONFIG", "devProjectDir is not configured as an absolute project directory", "run hs2-pilot dev setup first")
	}
	if checkRegularNoSymlink(projDir) != nil {
		return nil, protocol.E("INVALID_CONFIG", "devProjectDir must exist and must not be a symlink", "")
	}
	if target == "" || len(target) > 200 || strings.Contains(target, "\\") || strings.ContainsAny(target, "\x00\r\n") {
		return nil, protocol.E("INVALID_ARGUMENT", "target must be a clean relative .ts path", "")
	}
	if filepath.IsAbs(target) || strings.HasPrefix(target, "/") {
		return nil, protocol.E("INVALID_ARGUMENT", "target must be relative to devProjectDir, not absolute", "")
	}
	clean := filepath.Clean(target)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, protocol.E("INVALID_ARGUMENT", "target must not traverse outside devProjectDir", "")
	}
	if strings.ToLower(filepath.Ext(clean)) != ".ts" {
		return nil, protocol.E("INVALID_ARGUMENT", "target must have a .ts extension", "")
	}
	absTarget := filepath.Join(projDir, clean)
	if rel, err := filepath.Rel(projDir, absTarget); err != nil || strings.HasPrefix(rel, "..") {
		return nil, protocol.E("INVALID_ARGUMENT", "target escapes devProjectDir", "")
	}

	// Walk existing components: reject symlinks; track missing dirs to create under containment.
	relDir := filepath.Dir(clean)
	cur := projDir
	var missingDirs []string
	if relDir != "." {
		for _, part := range strings.Split(relDir, string(filepath.Separator)) {
			cur = filepath.Join(cur, part)
			fi, err := os.Lstat(cur)
			if err == nil {
				if fi.Mode()&os.ModeSymlink != 0 {
					return nil, protocol.E("INVALID_ARGUMENT", "target parent directory must not be a symlink", "")
				}
				if !fi.IsDir() {
					return nil, protocol.E("INVALID_ARGUMENT", "target parent path component is not a directory", "")
				}
			} else if os.IsNotExist(err) {
				missingDirs = append(missingDirs, cur)
			} else {
				return nil, protocol.E("INVALID_CONFIG", err.Error(), "")
			}
		}
	}
	if len(missingDirs) > 0 {
		resolvedExisting, rerr := filepath.EvalSymlinks(filepath.Dir(missingDirs[0]))
		projResolved, perr := filepath.EvalSymlinks(projDir)
		if rerr != nil || perr != nil || (resolvedExisting != projResolved && !strings.HasPrefix(resolvedExisting, projResolved+string(filepath.Separator))) {
			return nil, protocol.E("INVALID_ARGUMENT", "target parent resolves outside devProjectDir", "")
		}
	}
	if fi, err := os.Lstat(absTarget); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, protocol.E("INVALID_ARGUMENT", "refusing to write scaffold through symlink target", "")
		}
		return nil, protocol.E("SCAFFOLD_TARGET_EXISTS", "target file already exists; scaffold never overwrites existing files", "choose a new target path or remove the file manually")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, protocol.E("INVALID_CONFIG", "cannot stat target: "+err.Error(), "")
	}
	for _, d := range missingDirs {
		if err := os.Mkdir(d, 0700); err != nil && !os.IsExist(err) {
			return nil, protocol.E("SCAFFOLD_WRITE_FAILED", err.Error(), "")
		}
		_ = os.Chmod(d, 0700)
	}
	code := asString(tpl["code"])
	f, err := os.OpenFile(absTarget, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		if os.IsExist(err) {
			return nil, protocol.E("SCAFFOLD_TARGET_EXISTS", "target file was created concurrently; refusing to overwrite", "")
		}
		return nil, protocol.E("SCAFFOLD_WRITE_FAILED", err.Error(), "")
	}
	if _, err := f.WriteString(code); err != nil {
		f.Close()
		_ = os.Remove(absTarget)
		return nil, protocol.E("SCAFFOLD_WRITE_FAILED", err.Error(), "")
	}
	_ = f.Chmod(0600)
	if err := f.Close(); err != nil {
		return nil, protocol.E("SCAFFOLD_WRITE_FAILED", err.Error(), "")
	}
	relSlash := filepath.ToSlash(clean)
	return map[string]any{
		"scaffolded": true, "template": templateName, "target": relSlash, "bytes": len(code),
		"dtsVersion": tpl["dtsVersion"], "dtsSha256": tpl["dtsSha256"], "stale": tpl["stale"],
		"next": []string{
			"Review " + relSlash + " and ensure required target options are configured before running hotkeys/splits",
			"hs2-pilot dev build --entry " + relSlash + " --json",
			"hs2-pilot dev reload --expected-build-id <buildId> --json",
		},
	}, nil
}
