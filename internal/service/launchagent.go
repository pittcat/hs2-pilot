package service

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hs2-pilot/internal/config"
)

type Status struct {
	Running   bool   `json:"running"`
	Loaded    bool   `json:"launchAgentLoaded"`
	PID       int    `json:"pid,omitempty"`
	URL       string `json:"url"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
	PlistPath string `json:"plistPath"`
}

func PlistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", config.LaunchAgentLabel+".plist"), nil
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func renderPlist(exe, dir string) string {
	args := []string{exe, "service", "run", "--config-dir", dir}
	var argXML strings.Builder
	for _, a := range args {
		argXML.WriteString("      <string>" + xmlEscape(a) + "</string>\n")
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + xmlEscape(config.LaunchAgentLabel) + `</string>
  <key>ProgramArguments</key>
  <array>
` + argXML.String() + `  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>HS2_PILOT_CONFIG_DIR</key>
    <string>` + xmlEscape(dir) + `</string>
    <key>PATH</key>
    <string>/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ThrottleInterval</key>
  <integer>5</integer>
  <key>ProcessType</key>
  <string>Interactive</string>
</dict>
</plist>
`
}

func execLaunchctl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/launchctl", args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func serviceTarget() string { return domain() + "/" + config.LaunchAgentLabel }

func isLoaded() bool {
	_, err := execLaunchctl("print", serviceTarget())
	return err == nil
}

func HealthCheck(ctx context.Context, url string) bool {
	hc := &http.Client{Timeout: 700 * time.Millisecond, Transport: &http.Transport{Proxy: nil}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(strings.TrimSuffix(url, "/mcp"), "/")+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var m map[string]any
	if json.NewDecoder(resp.Body).Decode(&m) != nil {
		return false
	}
	return m["ok"] == true
}

func StatusNow(dir string) Status {
	pp, _ := PlistPath()
	cfg := config.LoadOrDefault(dir)
	st := Status{URL: cfg.URL(), PlistPath: pp}
	st.Loaded = isLoaded()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st.Running = HealthCheck(ctx, cfg.URL())
	if st.Running {
		st.Message = "service is responding on loopback"
	} else {
		st.Code = "SERVICE_OFFLINE"
		st.Message = "service is not responding; run hs2-pilot service install"
	}
	return st
}

func Install(dir string) (Status, error) {
	if _, err := config.Load(dir); err != nil {
		return Status{}, errors.New("config not initialized; run hs2-pilot config init first")
	}
	exe, err := os.Executable()
	if err != nil {
		return Status{}, err
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return Status{}, err
	}
	pp, err := PlistPath()
	if err != nil {
		return Status{}, err
	}
	if err := os.MkdirAll(filepath.Dir(pp), 0755); err != nil {
		return Status{}, err
	}
	plist := renderPlist(exe, dir)
	existing, _ := os.ReadFile(pp)
	plistChanged := string(existing) != plist
	if err := os.WriteFile(pp, []byte(plist), 0644); err != nil {
		return Status{}, err
	}
	if isLoaded() {
		if st := StatusNow(dir); st.Running && !plistChanged {
			return st, nil
		}
		_, _ = execLaunchctl("bootout", serviceTarget())
		if !isLoaded() {
			if _, berr := execLaunchctl("bootstrap", domain(), pp); berr != nil {
				return Status{}, fmt.Errorf("launchctl re-bootstrap failed: %w", berr)
			}
		}
	} else {
		out, berr := execLaunchctl("bootstrap", domain(), pp)
		if berr != nil {
			if isLoaded() {
				_, _ = execLaunchctl("kickstart", "-k", serviceTarget())
			} else {
				return Status{}, fmt.Errorf("launchctl bootstrap failed: %s", out)
			}
		}
	}
	return waitOnline(dir, 8*time.Second)
}

func Start(dir string) (Status, error) {
	pp, err := PlistPath()
	if err != nil {
		return Status{}, err
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if !isLoaded() {
			out, berr := execLaunchctl("bootstrap", domain(), pp)
			if berr != nil && !isLoaded() {
				lastErr = fmt.Errorf("launchctl bootstrap failed: %s", out)
				time.Sleep(300 * time.Millisecond)
				continue
			}
		} else {
			_, _ = execLaunchctl("kickstart", "-k", serviceTarget())
		}
		st, werr := waitOnline(dir, 4*time.Second)
		if werr == nil {
			return st, nil
		}
		lastErr = werr
		time.Sleep(300 * time.Millisecond)
	}
	st := StatusNow(dir)
	st.Code = "PORT_CONFLICT_OR_START_FAILED"
	if lastErr != nil {
		st.Message = lastErr.Error()
	}
	return st, errors.New(st.Message)
}

func waitOnline(dir string, timeout time.Duration) (Status, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := StatusNow(dir)
		if st.Running {
			return st, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	st := StatusNow(dir)
	st.Code = "PORT_CONFLICT_OR_START_FAILED"
	st.Message = "service did not become ready; check launchctl print " + serviceTarget() + " and whether " + st.URL + " is already bound"
	return st, errors.New(st.Message)
}

func Stop(dir string) (Status, error) {
	if isLoaded() {
		out, err := execLaunchctl("bootout", serviceTarget())
		if err != nil && isLoaded() {
			return Status{}, fmt.Errorf("launchctl bootout failed: %s", out)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := StatusNow(dir)
		if !st.Running && !isLoaded() {
			time.Sleep(150 * time.Millisecond)
			return st, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	st := StatusNow(dir)
	if !st.Running && !isLoaded() {
		time.Sleep(150 * time.Millisecond)
		return st, nil
	}
	return st, errors.New("service still responding after stop")
}

func Uninstall(dir string) (Status, error) {
	st, err := Stop(dir)
	pp, perr := PlistPath()
	if perr == nil {
		if rerr := os.Remove(pp); rerr != nil && !os.IsNotExist(rerr) {
			return st, rerr
		}
	}
	return st, err
}
