package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

type Caller interface {
	Call(ctx context.Context, op string, args map[string]any) (any, error)
}

type SubmitFunc func(ctx context.Context, fn func(context.Context) (any, error)) (any, error)

type TmuxTarget struct {
	Server  string `json:"server"`
	Client  string `json:"client,omitempty"`
	Session string `json:"session"`
	Window  string `json:"window"`
	Pane    string `json:"pane"`
}

type Event struct {
	EventID      string      `json:"eventId"`
	ProjectAlias string      `json:"projectAlias"`
	WindowID     int         `json:"windowId"`
	Title        string      `json:"title,omitempty"`
	Tmux         *TmuxTarget `json:"tmux,omitempty"`
}

type HistoryItem struct {
	EventID                string      `json:"eventId"`
	ProjectAlias           string      `json:"projectAlias"`
	WindowID               int         `json:"windowId"`
	WindowPID              int         `json:"windowPid,omitempty"`
	Tmux                   *TmuxTarget `json:"tmux,omitempty"`
	Status                 string      `json:"status"`
	Reason                 string      `json:"reason,omitempty"`
	NotificationPermission bool        `json:"notificationPermission"`
	CreatedAt              time.Time   `json:"createdAt"`
	ClickedAt              *time.Time  `json:"clickedAt,omitempty"`
}

type Manager struct {
	Dir         string
	Cfg         config.Config
	Caller      Caller
	Submit      SubmitFunc
	TmuxRunner  func(ctx context.Context, path string, args []string) (string, error)
	clickSecret []byte
	now         func() time.Time
}

func NewManager(dir string, cfg config.Config, caller Caller, submit SubmitFunc) (*Manager, error) {
	if cfg.TmuxPath == "" {
		cfg.TmuxPath = "/usr/bin/tmux"
	}
	p := filepath.Join(dir, "notify-click-secret")
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		secret := []byte(hex.EncodeToString(raw))
		if err := config.AtomicWrite(p, secret, 0600); err != nil {
			return nil, err
		}
		data = secret
	} else if err != nil {
		return nil, err
	} else if fi, _ := os.Stat(p); fi != nil && fi.Mode().Perm()&0077 != 0 {
		return nil, errors.New("notify-click-secret permissions too open (want 0600)")
	}
	return &Manager{Dir: dir, Cfg: cfg, Caller: caller, Submit: submit, clickSecret: bytes.TrimSpace(data), now: time.Now}, nil
}

func (m *Manager) historyPath() string { return filepath.Join(m.Dir, "notify-history.json") }
func (m *Manager) dedupPath() string   { return filepath.Join(m.Dir, "notify-dedup.json") }

func (m *Manager) loadHistory() ([]HistoryItem, error) {
	data, err := os.ReadFile(m.historyPath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []HistoryItem
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Manager) saveHistory(items []HistoryItem) error {
	if len(items) > 200 {
		items = items[len(items)-200:]
	}
	data, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return config.AtomicWrite(m.historyPath(), data, 0600)
}

func (m *Manager) History(limit int) (map[string]any, error) {
	items, err := m.loadHistory()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rev := make([]HistoryItem, 0, min(limit, len(items)))
	for i := len(items) - 1; i >= 0 && len(rev) < limit; i-- {
		rev = append(rev, items[i])
	}
	return map[string]any{"items": rev, "count": len(rev)}, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

var (
	eventIDRe    = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	tokenPartRe  = regexp.MustCompile(`^[A-Za-z0-9_.$-]{1,64}$`)
	paneRe       = regexp.MustCompile(`^%[0-9]{1,12}$`)
	windowPartRe = regexp.MustCompile(`^(@[0-9]{1,12}|[A-Za-z0-9_.-]{1,64})$`)
	serverNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)
)

func (m *Manager) validateEvent(ev *Event) error {
	if !eventIDRe.MatchString(ev.EventID) {
		return protocol.E("INVALID_ARGUMENT", "invalid eventId", "")
	}
	if ev.ProjectAlias == "" || len(ev.ProjectAlias) > 64 || strings.ContainsAny(ev.ProjectAlias, "\r\n\x00") {
		return protocol.E("INVALID_ARGUMENT", "projectAlias must be 1..64 chars without control chars", "")
	}
	if ev.WindowID <= 0 {
		return protocol.E("INVALID_ARGUMENT", "windowId must be positive", "")
	}
	if ev.Title != "" && (len(ev.Title) > 80 || strings.ContainsAny(ev.Title, "\r\n\x00")) {
		return protocol.E("INVALID_ARGUMENT", "invalid title", "")
	}
	if ev.Tmux != nil {
		allowed := false
		for _, s := range m.Cfg.AllowedTmuxServers {
			if s == ev.Tmux.Server {
				allowed = true
			}
		}
		if !allowed {
			return protocol.E("TMUX_SERVER_NOT_ALLOWED", "tmux server is not in config whitelist", "add the socket/server identifier to allowedTmuxServers")
		}
		if ev.Tmux.Server != "default" && !strings.HasPrefix(ev.Tmux.Server, "/") && !serverNameRe.MatchString(ev.Tmux.Server) {
			return protocol.E("INVALID_ARGUMENT", "invalid tmux server name", "")
		}
		if !tokenPartRe.MatchString(ev.Tmux.Session) || !windowPartRe.MatchString(ev.Tmux.Window) || !paneRe.MatchString(ev.Tmux.Pane) {
			return protocol.E("INVALID_ARGUMENT", "invalid tmux session/window/pane identifier", "")
		}
		if ev.Tmux.Client != "" && (len(ev.Tmux.Client) > 128 || strings.HasPrefix(ev.Tmux.Client, "-") || strings.ContainsAny(ev.Tmux.Client, "\r\n\x00")) {
			return protocol.E("INVALID_ARGUMENT", "invalid tmux client identifier", "")
		}
	}
	return nil
}

func (m *Manager) socketArgs(server string) []string {
	if server == "" || server == "default" {
		return nil
	}
	if strings.HasPrefix(server, "/") {
		return []string{"-S", server}
	}
	return []string{"-L", server}
}

func (m *Manager) runTmux(ctx context.Context, server string, args ...string) (string, error) {
	full := append(m.socketArgs(server), args...)
	if m.TmuxRunner != nil {
		return m.TmuxRunner(ctx, m.Cfg.TmuxPath, full)
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, m.Cfg.TmuxPath, full...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/opt/homebrew/bin", "LANG=en_US.UTF-8", "LC_ALL=en_US.UTF-8"}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err != nil {
		return "", errors.New(redactTmux(strings.TrimSpace(out.String())))
	}
	return strings.TrimSpace(out.String()), nil
}

func redactTmux(s string) string {
	if len(s) > 240 {
		return s[:240]
	}
	return s
}

func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) { m.HandleEventHTTP(w, r) }

func (m *Manager) HandleEventHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "code": "METHOD_NOT_ALLOWED"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	var ev Event
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ev); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "INVALID_ARGUMENT", "message": "invalid event JSON"})
		return
	}
	if err := m.validateEvent(&ev); err != nil {
		writeCoded(w, err)
		return
	}
	if !m.Cfg.NotifyEnabled {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "code": "NOTIFY_DISABLED"})
		return
	}
	res, err := m.Submit(r.Context(), func(ctx context.Context) (any, error) { return m.processEvent(ctx, &ev) })
	if err != nil {
		writeCoded(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeCoded(w http.ResponseWriter, err error) {
	var ce *protocol.CodedError
	if errors.As(err, &ce) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": ce.Code, "message": ce.Message, "recovery": ce.Recovery})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "code": "INTERNAL_ERROR"})
}

func (m *Manager) processEvent(ctx context.Context, ev *Event) (map[string]any, error) {
	var seen map[string]time.Time
	if data, err := os.ReadFile(m.dedupPath()); err == nil {
		_ = json.Unmarshal(data, &seen)
	}
	if seen == nil {
		seen = map[string]time.Time{}
	}
	now := m.now()
	if prev, ok := seen[ev.EventID]; ok && now.Sub(prev) < 7*24*time.Hour {
		return map[string]any{"accepted": true, "duplicate": true, "eventId": ev.EventID}, nil
	}
	for k, ts := range seen {
		if now.Sub(ts) > 7*24*time.Hour {
			delete(seen, k)
		}
	}
	if len(seen) >= 4096 {
		var oldestKey string
		oldest := now
		for k, ts := range seen {
			if ts.Before(oldest) {
				oldest, oldestKey = ts, k
			}
		}
		delete(seen, oldestKey)
	}
	seen[ev.EventID] = now
	dd, _ := json.Marshal(seen)
	if err := config.AtomicWrite(m.dedupPath(), dd, 0600); err != nil {
		return nil, err
	}

	// Verify the terminal window identity at event time and pin its PID.
	ins, err := m.Caller.Call(ctx, "windows.inspect", map[string]any{"ids": []any{ev.WindowID}})
	if err != nil {
		return nil, err
	}
	arr, _ := ins.(map[string]any)["windows"].([]any)
	if len(arr) == 0 || arr[0] == nil {
		return nil, protocol.E("WINDOW_NOT_FOUND", "terminal window no longer exists; refusing to notify with a stale jump target", "")
	}
	wm, _ := arr[0].(map[string]any)
	pid := numIntAny(wm["pid"])

	title := ev.Title
	if title == "" {
		title = ev.ProjectAlias + " · Agent 完成"
	}
	items, _ := m.loadHistory()
	item := HistoryItem{
		EventID: ev.EventID, ProjectAlias: ev.ProjectAlias, WindowID: ev.WindowID, WindowPID: pid,
		Tmux: ev.Tmux, CreatedAt: now, Status: "received",
	}
	items = append(items, item)
	_ = m.saveHistory(items)

	res, berr := m.Caller.Call(ctx, "notify.enqueue", map[string]any{
		"item": map[string]any{"eventId": ev.EventID, "projectAlias": ev.ProjectAlias, "windowId": ev.WindowID, "title": title},
		"url":  m.Cfg.URL(), "token": string(m.clickSecret),
	})
	status := "notified"
	perm := false
	reason := ""
	if berr != nil {
		status = "failed_to_deliver"
		reason = berr.Error()
	} else if rm, ok := res.(map[string]any); ok {
		perm, _ = rm["permission"].(bool)
		if !perm {
			status = "history_only_permission_denied"
			reason = "system notification permission not granted; query notify history locally"
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].EventID == ev.EventID {
			items[i].Status = status
			items[i].Reason = reason
			items[i].NotificationPermission = perm
			break
		}
	}
	_ = m.saveHistory(items)
	if berr != nil {
		return nil, protocol.E("NOTIFY_DELIVERY_FAILED", "event recorded in local history but notification could not be shown: "+berr.Error(), "run hs2-pilot notify load to load the resident notify module")
	}
	return map[string]any{"accepted": true, "duplicate": false, "eventId": ev.EventID, "status": status, "notificationPermission": perm}, nil
}

func (m *Manager) HandleClickHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false})
		return
	}
	h := r.Header.Get("Authorization")
	token := []byte(strings.TrimPrefix(h, "Bearer "))
	if !strings.HasPrefix(h, "Bearer ") || subtle.ConstantTimeCompare(token, m.clickSecret) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var in struct {
		EventID string `json:"eventId"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || !eventIDRe.MatchString(in.EventID) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false})
		return
	}
	res, err := m.Submit(r.Context(), func(ctx context.Context) (any, error) { return m.processClick(ctx, in.EventID) })
	if err != nil {
		writeCoded(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (m *Manager) processClick(ctx context.Context, eventID string) (map[string]any, error) {
	items, err := m.loadHistory()
	if err != nil {
		return nil, err
	}
	idx := -1
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].EventID == eventID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, protocol.E("EVENT_NOT_FOUND", "event is not in local notification history", "")
	}
	now := m.now()
	items[idx].ClickedAt = &now

	mark := func(status, reason string) {
		items[idx].Status = status
		items[idx].Reason = reason
		_ = m.saveHistory(items)
	}

	res, err := m.jump(ctx, &items[idx])
	if err != nil {
		mark("click_failed", err.Error())
		return nil, err
	}
	mark("jumped", "")
	return res, nil
}

type tmuxClient struct {
	Name    string
	Session string
	Window  string
	Pane    string
	TTY     string
}

func clientMap(c *tmuxClient) map[string]any {
	if c == nil {
		return nil
	}
	return map[string]any{"name": c.Name, "sessionId": c.Session, "windowId": c.Window, "paneId": c.Pane, "tty": c.TTY}
}

func codedData(err error) map[string]any {
	var ce *protocol.CodedError
	if errors.As(err, &ce) {
		return ce.Data
	}
	return nil
}

func (m *Manager) listClients(ctx context.Context, server, sessionID string) ([]tmuxClient, error) {
	out, err := m.runTmux(ctx, server, "list-clients", "-t", sessionID, "-F", "#{client_name}\t#{session_id}\t#{window_id}\t#{pane_id}\t#{client_tty}")
	if err != nil {
		return nil, err
	}
	var clients []tmuxClient
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 5 || f[0] == "" || f[1] == "" || f[2] == "" || f[3] == "" {
			return nil, fmt.Errorf("malformed list-clients output")
		}
		if f[1] != sessionID {
			continue
		}
		clients = append(clients, tmuxClient{Name: f[0], Session: f[1], Window: f[2], Pane: f[3], TTY: f[4]})
	}
	return clients, nil
}

func numIntAny(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

func (m *Manager) verifyTerminal(ctx context.Context, item *HistoryItem, changed map[string]any) error {
	res, err := m.Caller.Call(ctx, "windows.inspect", map[string]any{"ids": []any{item.WindowID}})
	if err != nil {
		return err
	}
	arr, _ := res.(map[string]any)["windows"].([]any)
	if len(arr) == 0 || arr[0] == nil {
		ce := protocol.E("TERMINAL_WINDOW_GONE", "terminal window no longer exists; no tmux client or focus change was made after this check", "")
		if changed != nil {
			ce.Data = map[string]any{"changed": changed}
		}
		return ce
	}
	wm, _ := arr[0].(map[string]any)
	if numIntAny(wm["pid"]) != item.WindowPID {
		ce := protocol.E("WINDOW_IDENTITY_MISMATCH", "terminal window ID reused by a different process", "")
		if changed != nil {
			ce.Data = map[string]any{"changed": changed}
		}
		return ce
	}
	return nil
}

func (m *Manager) jump(ctx context.Context, item *HistoryItem) (map[string]any, error) {
	if item.Tmux == nil {
		return nil, protocol.E("NO_TMUX_TARGET", "event has no tmux target to focus", "")
	}
	t := item.Tmux
	if err := m.validateEvent(&Event{EventID: item.EventID, ProjectAlias: item.ProjectAlias, WindowID: item.WindowID, Tmux: t}); err != nil {
		return nil, err
	}

	// Resolve the target from tmux listings instead of asking the expected pane about itself.
	windowsOut, err := m.runTmux(ctx, t.Server, "list-windows", "-t", t.Session, "-F", "#{session_id}\t#{window_id}\t#{window_name}")
	if err != nil {
		return nil, protocol.E("TMUX_SESSION_GONE", "tmux session no longer exists: "+err.Error(), "open the session or choose another target")
	}
	sessionID := ""
	resolvedWindowID := ""
	for _, line := range strings.Split(windowsOut, "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) != 3 || f[0] == "" {
			continue
		}
		if sessionID == "" {
			sessionID = f[0]
		}
		if f[0] != sessionID {
			continue
		}
		if (strings.HasPrefix(t.Window, "@") && f[1] == t.Window) || (!strings.HasPrefix(t.Window, "@") && f[2] == t.Window) {
			resolvedWindowID = f[1]
		}
	}
	if sessionID == "" {
		return nil, protocol.E("TMUX_SESSION_GONE", "tmux session has no windows or no longer exists", "")
	}
	if resolvedWindowID == "" {
		return nil, protocol.E("TMUX_WINDOW_GONE", "target tmux window is no longer in the recorded session", "choose a fresh notification")
	}
	panesOut, err := m.runTmux(ctx, t.Server, "list-panes", "-t", resolvedWindowID, "-F", "#{pane_id}\t#{pane_dead}\t#{pane_active}\t#{session_id}\t#{window_id}")
	if err != nil {
		return nil, protocol.E("TMUX_PANE_GONE", "target tmux pane is gone: "+err.Error(), "choose an existing pane")
	}
	targetPaneFound := false
	windowMapMismatch := false
	for _, line := range strings.Split(panesOut, "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) != 5 {
			continue
		}
		if f[0] != t.Pane {
			continue
		}
		if f[1] != "0" {
			return nil, protocol.E("TMUX_PANE_GONE", "target tmux pane is dead", "choose an existing pane")
		}
		if f[3] != sessionID || f[4] != resolvedWindowID {
			windowMapMismatch = true
		}
		targetPaneFound = true
	}
	if windowMapMismatch {
		return nil, protocol.E("TMUX_MAPPING_CHANGED", "pane/session mapping does not match the recorded target", "choose a fresh notification")
	}
	if !targetPaneFound {
		return nil, protocol.E("TMUX_PANE_GONE", "target tmux pane is not in the recorded window", "choose an existing pane")
	}

	clients, err := m.listClients(ctx, t.Server, sessionID)
	if err != nil {
		return nil, protocol.E("TMUX_CLIENT_QUERY_FAILED", "failed to list tmux clients: "+err.Error(), "repair the tmux server or choose another target")
	}
	var chosen *tmuxClient
	if t.Client != "" {
		for i := range clients {
			if clients[i].Name == t.Client {
				chosen = &clients[i]
				break
			}
		}
		if chosen == nil {
			return nil, protocol.E("TMUX_CLIENT_GONE", "recorded tmux client is not attached to this session", "reopen the terminal client or specify a current one")
		}
	} else if len(clients) > 1 {
		names := make([]string, 0, len(clients))
		for _, c := range clients {
			names = append(names, c.Name)
		}
		return nil, &protocol.CodedError{Code: "AMBIGUOUS_TMUX_CLIENT", Message: "multiple tmux clients attached to target session; refusing to guess", Data: map[string]any{"candidates": names}}
	} else if len(clients) == 1 {
		chosen = &clients[0]
	}

	// All read checks complete: only now may tmux or window focus change.
	if err := m.verifyTerminal(ctx, item, nil); err != nil {
		return nil, err
	}
	var before *tmuxClient
	if chosen != nil {
		c := *chosen
		before = &c
	}
	changed := map[string]any{
		"client":       "",
		"switched":     false,
		"selectedPane": false,
	}
	if chosen != nil {
		changed["client"] = chosen.Name
		if _, err := m.runTmux(ctx, t.Server, "switch-client", "-c", chosen.Name, "-t", sessionID+":"+resolvedWindowID); err != nil {
			return nil, &protocol.CodedError{Code: "TMUX_SWITCH_FAILED", Message: "switch-client failed before selecting pane: " + err.Error(), Recovery: "read current client and pane state before retrying", Data: map[string]any{"changed": changed}}
		}
		changed["switched"] = true
	}
	if _, err := m.runTmux(ctx, t.Server, "select-pane", "-t", t.Pane); err != nil {
		return nil, &protocol.CodedError{Code: "TMUX_SELECT_PANE_FAILED", Message: "select-pane failed after switch-client; tmux state may have partially changed: " + err.Error(), Recovery: "read tmux client and pane state before retrying", Data: map[string]any{"changed": changed}}
	}
	changed["selectedPane"] = true

	// Independent readback from the actual client list and window panes.
	afterClients, err := m.listClients(ctx, t.Server, sessionID)
	if err != nil {
		return nil, &protocol.CodedError{Code: "TMUX_VERIFY_FAILED", Message: "could not read back tmux clients after writes: " + err.Error(), Recovery: "inspect tmux client and pane state; do not blindly retry", Data: map[string]any{"changed": changed}}
	}
	var afterClient *tmuxClient
	if chosen != nil {
		for i := range afterClients {
			if afterClients[i].Name == chosen.Name {
				c := afterClients[i]
				afterClient = &c
				break
			}
		}
		if afterClient == nil {
			return nil, &protocol.CodedError{Code: "TMUX_STATE_MISMATCH", Message: "client disappeared after switch-client", Recovery: "inspect tmux client state; do not blindly retry", Data: map[string]any{"changed": changed, "expected": map[string]any{"sessionId": sessionID, "windowId": resolvedWindowID, "paneId": t.Pane}}}
		}
		if afterClient.Session != sessionID || afterClient.Window != resolvedWindowID || afterClient.Pane != t.Pane {
			return nil, &protocol.CodedError{Code: "TMUX_STATE_MISMATCH", Message: "client active session/window/pane does not match the requested target after writes", Recovery: "inspect tmux client state; do not blindly retry", Data: map[string]any{"changed": changed, "expected": map[string]any{"sessionId": sessionID, "windowId": resolvedWindowID, "paneId": t.Pane}, "observed": clientMap(afterClient)}}
		}
	}
	panesAfter, err := m.runTmux(ctx, t.Server, "list-panes", "-t", resolvedWindowID, "-F", "#{pane_id}\t#{pane_dead}\t#{pane_active}")
	if err != nil {
		return nil, &protocol.CodedError{Code: "TMUX_VERIFY_FAILED", Message: "could not read back tmux panes after writes: " + err.Error(), Recovery: "inspect tmux pane state; do not blindly retry", Data: map[string]any{"changed": changed}}
	}
	paneActive := false
	for _, line := range strings.Split(panesAfter, "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) == 3 && f[0] == t.Pane && f[2] == "1" && f[1] == "0" {
			paneActive = true
		}
	}
	if !paneActive {
		return nil, &protocol.CodedError{Code: "TMUX_STATE_MISMATCH", Message: "target pane is not active after select-pane", Recovery: "inspect tmux pane state; do not blindly retry", Data: map[string]any{"changed": changed, "expected": map[string]any{"sessionId": sessionID, "windowId": resolvedWindowID, "paneId": t.Pane}, "observed": strings.Split(strings.TrimSpace(panesAfter), "\n")}}
	}

	if err := m.verifyTerminal(ctx, item, changed); err != nil {
		return nil, err
	}
	if _, err := m.Caller.Call(ctx, "window.focus", map[string]any{"id": item.WindowID, "pid": item.WindowPID}); err != nil {
		return nil, err
	}
	gotID := 0
	focusDeadline := time.Now().Add(2 * time.Second)
	for {
		fres, ferr := m.Caller.Call(ctx, "window.focused", map[string]any{"includeTitle": false})
		if ferr == nil {
			fw, _ := fres.(map[string]any)["window"].(map[string]any)
			if fw != nil {
				gotID = numIntAny(fw["id"])
			}
		}
		if gotID == item.WindowID || time.Now().After(focusDeadline) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if gotID != item.WindowID {
		return nil, &protocol.CodedError{Code: "FOCUS_NOT_CONFIRMED", Message: fmt.Sprintf("focused window is %d, expected %d; refusing to claim success", gotID, item.WindowID), Recovery: "inspect focused window and tmux client state", Data: map[string]any{"changed": changed, "focusedId": gotID, "expectedWindowId": item.WindowID}}
	}

	out := map[string]any{
		"jumped":                  true,
		"eventId":                 item.EventID,
		"windowId":                item.WindowID,
		"windowPid":               item.WindowPID,
		"expected":                map[string]any{"sessionId": sessionID, "windowId": resolvedWindowID, "paneId": t.Pane},
		"tmuxChanged":             chosen != nil,
		"zeroClientCompatibility": chosen == nil,
		"changed":                 changed,
		"focusedId":               gotID,
	}
	if chosen != nil {
		out["client"] = chosen.Name
		out["clientBefore"] = clientMap(before)
		out["clientState"] = clientMap(afterClient)
	}
	return out, nil
}

func (m *Manager) TestNotify(ctx context.Context, title, body, eventID string) (map[string]any, error) {
	_ = body
	if eventID == "" {
		eventID = "test-" + fmt.Sprint(time.Now().UnixNano())
	}
	if !eventIDRe.MatchString(eventID) || len(title) == 0 || len(title) > 80 {
		return nil, protocol.E("INVALID_ARGUMENT", "invalid test notification fields", "")
	}
	res, err := m.Caller.Call(ctx, "notify.enqueue", map[string]any{
		"item": map[string]any{"eventId": eventID, "title": title},
		"url":  m.Cfg.URL(), "token": string(m.clickSecret),
	})
	if err != nil {
		return nil, err
	}
	m2, _ := res.(map[string]any)
	return map[string]any{"sent": true, "eventId": eventID, "result": m2}, nil
}
