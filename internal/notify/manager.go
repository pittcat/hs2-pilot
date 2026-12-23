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
	EventID                 string      `json:"eventId"`
	ProjectAlias            string      `json:"projectAlias"`
	WindowID                int         `json:"windowId"`
	WindowPID               int         `json:"windowPid,omitempty"`
	Tmux                    *TmuxTarget `json:"tmux,omitempty"`
	Status                  string      `json:"status"`
	Reason                  string      `json:"reason,omitempty"`
	NotificationPermission  bool        `json:"notificationPermission"`
	CreatedAt               time.Time   `json:"createdAt"`
	ClickedAt               *time.Time  `json:"clickedAt,omitempty"`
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

func min(a, b int) int { if a < b { return a }; return b }

var (
	eventIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	tokenPartRe = regexp.MustCompile(`^[A-Za-z0-9_.$-]{1,64}$`)
	paneRe = regexp.MustCompile(`^%[0-9]{1,12}$`)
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
	pid, _ := wm["pid"].(float64)

	title := ev.Title
	if title == "" {
		title = ev.ProjectAlias + " · Agent 完成"
	}
	items, _ := m.loadHistory()
	item := HistoryItem{
		EventID: ev.EventID, ProjectAlias: ev.ProjectAlias, WindowID: ev.WindowID, WindowPID: int(pid),
		Tmux: ev.Tmux, CreatedAt: now, Status: "received",
	}
	items = append(items, item)
	_ = m.saveHistory(items)

	res, berr := m.Caller.Call(ctx, "notify.enqueue", map[string]any{
		"item": map[string]any{"eventId": ev.EventID, "projectAlias": ev.ProjectAlias, "windowId": ev.WindowID, "title": title},
		"url": m.Cfg.URL(), "token": string(m.clickSecret),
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

func (m *Manager) jump(ctx context.Context, item *HistoryItem) (map[string]any, error) {
	if item.Tmux == nil {
		return nil, protocol.E("NO_TMUX_TARGET", "event has no tmux target to focus", "")
	}
	t := item.Tmux
	if err := m.validateEvent(&Event{EventID: item.EventID, ProjectAlias: item.ProjectAlias, WindowID: item.WindowID, Tmux: t}); err != nil {
		return nil, err
	}
	sessionID, err := m.runTmux(ctx, t.Server, "display-message", "-p", "-t", t.Session, "#{session_id}")
	if err != nil {
		return nil, protocol.E("TMUX_SESSION_GONE", "tmux session no longer exists: "+err.Error(), "open the session or choose another target")
	}
	out, err := m.runTmux(ctx, t.Server, "display-message", "-p", "-t", t.Pane, "#{session_id}\t#{window_id}\t#{pane_id}\t#{pane_dead}")
	if err != nil {
		return nil, protocol.E("TMUX_PANE_GONE", "target tmux pane is gone: "+err.Error(), "choose an existing pane")
	}
	parts := strings.Split(out, "\t")
	if len(parts) != 4 || parts[3] != "0" || parts[2] != t.Pane || parts[0] != sessionID {
		return nil, protocol.E("TMUX_MAPPING_CHANGED", "pane/session mapping does not match the recorded target", "choose a fresh notification")
	}
	winOut, err := m.runTmux(ctx, t.Server, "display-message", "-p", "-t", t.Pane, "#{window_id}")
	if err != nil || winOut != parts[1] {
		return nil, protocol.E("TMUX_MAPPING_CHANGED", "window ID mismatch for target pane", "")
	}

	clientsOut, _ := m.runTmux(ctx, t.Server, "list-clients", "-t", sessionID, "-F", "#{client_name}\t#{session_id}")
	var clients []string
	for _, line := range strings.Split(clientsOut, "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) == 2 && f[1] == sessionID && f[0] != "" {
			clients = append(clients, f[0])
		}
	}
	chosenClient := ""
	if t.Client != "" {
		for _, c := range clients {
			if c == t.Client {
				chosenClient = c
			}
		}
		if chosenClient == "" {
			return nil, protocol.E("TMUX_CLIENT_GONE", "recorded tmux client is not attached to this session", "reopen the terminal client or specify a current one")
		}
	} else if len(clients) > 1 {
		return nil, &protocol.CodedError{Code: "AMBIGUOUS_TMUX_CLIENT", Message: "multiple tmux clients attached to target session; refusing to guess", Data: map[string]any{"candidates": clients}}
	} else if len(clients) == 1 {
		chosenClient = clients[0]
	}

	if chosenClient != "" {
		if _, err := m.runTmux(ctx, t.Server, "switch-client", "-c", chosenClient, "-t", sessionID+":"+parts[1]+"."+t.Pane); err != nil {
			return nil, protocol.E("TMUX_SWITCH_FAILED", err.Error(), "")
		}
	}
	if _, err := m.runTmux(ctx, t.Server, "select-pane", "-t", t.Pane); err != nil {
		return nil, protocol.E("TMUX_PANE_GONE", err.Error(), "")
	}

	ins, err := m.Caller.Call(ctx, "windows.inspect", map[string]any{"ids": []any{item.WindowID}})
	if err != nil {
		return nil, err
	}
	arr, _ := ins.(map[string]any)["windows"].([]any)
	if len(arr) == 0 || arr[0] == nil {
		return nil, protocol.E("TERMINAL_WINDOW_GONE", "terminal window no longer exists; no other window was focused", "")
	}
	wm, _ := arr[0].(map[string]any)
	if int(wm["pid"].(float64)) != item.WindowPID {
		return nil, protocol.E("WINDOW_IDENTITY_MISMATCH", "terminal window ID reused by a different process", "")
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
				gotID = int(fw["id"].(float64))
			}
		}
		if gotID == item.WindowID || time.Now().After(focusDeadline) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if gotID != item.WindowID {
		return nil, protocol.E("FOCUS_NOT_CONFIRMED", fmt.Sprintf("focused window is %d, expected %d; refusing to claim success", gotID, item.WindowID), "")
	}
	return map[string]any{"jumped": true, "eventId": item.EventID, "windowId": item.WindowID, "client": chosenClient}, nil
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
		"url": m.Cfg.URL(), "token": string(m.clickSecret),
	})
	if err != nil {
		return nil, err
	}
	m2, _ := res.(map[string]any)
	return map[string]any{"sent": true, "eventId": eventID, "result": m2}, nil
}
