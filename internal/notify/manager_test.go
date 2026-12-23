package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

func newTestManager(t *testing.T, caller Caller, runner func(context.Context, string, []string) (string, error)) *Manager {
	t.Helper()
	cfg := config.Config{TmuxPath: "/opt/homebrew/bin/tmux", AllowedTmuxServers: []string{"default"}, NotifyEnabled: true}
	m, err := NewManager(t.TempDir(), cfg, caller, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runner != nil {
		m.TmuxRunner = runner
	}
	return m
}

func TestValidationWhitelistAndTmuxClientAmbiguity(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{TmuxPath: "/bin/true", AllowedTmuxServers: []string{"default"}, NotifyEnabled: true}
	m, err := NewManager(dir, cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	bad := Event{EventID: "ev-1", ProjectAlias: "p", WindowID: 5, Tmux: &TmuxTarget{Server: "evil; rm -rf", Session: "$1", Window: "1", Pane: "%1"}}
	if err := m.validateEvent(&bad); err == nil {
		t.Fatal("non-whitelist server accepted")
	}
	badClient := Event{EventID: "ev-2", ProjectAlias: "p", WindowID: 5, Tmux: &TmuxTarget{Server: "default", Session: "$1", Window: "1", Pane: "%1", Client: "-x; touch /tmp/pwn"}}
	if err := m.validateEvent(&badClient); err == nil {
		t.Fatal("leading-dash client accepted")
	}
}

type fakeCaller struct {
	termPid      int
	termGone     bool
	goneAfter    int // if >0, inspect calls after this return missing window
	inspectCalls int
	focusCalls   int
	focusedID    int
}

func (f *fakeCaller) Call(ctx context.Context, op string, args map[string]any) (any, error) {
	switch op {
	case "windows.inspect":
		f.inspectCalls++
		ids, _ := args["ids"].([]any)
		arr := make([]any, 0, len(ids))
		for _, raw := range ids {
			id := 0
			switch v := raw.(type) {
			case int:
				id = v
			case float64:
				id = int(v)
			}
			if f.termGone || (f.goneAfter > 0 && f.inspectCalls > f.goneAfter) || id != 99 {
				arr = append(arr, nil)
				continue
			}
			arr = append(arr, map[string]any{"id": id, "pid": f.termPid})
		}
		return map[string]any{"windows": arr, "focusedId": f.focusedID}, nil
	case "window.focus":
		f.focusCalls++
		id := int(toFloat(args["id"]))
		pid := int(toFloat(args["pid"]))
		if f.termGone || id != 99 || pid != f.termPid {
			return nil, protocol.E("WINDOW_NOT_FOUND", "window gone", "")
		}
		f.focusedID = id
		return map[string]any{"id": id, "accepted": true}, nil
	case "window.focused":
		if f.focusedID == 0 {
			return map[string]any{"focused": false, "window": nil}, nil
		}
		return map[string]any{"focused": true, "window": map[string]any{"id": f.focusedID}}, nil
	}
	return nil, fmt.Errorf("unexpected caller op %s", op)
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case int:
		return float64(n)
	case float64:
		return n
	}
	return 0
}

type fakePane struct {
	id     string
	window string
}

type fakeTmux struct {
	clients      []tmuxClient
	panes        []fakePane
	activePane   string
	windowsOut   string
	listErr      error
	listAfterOps error
	ops          []string
	failSwitch   bool
	failSelect   bool
	ignoreSwitch bool
	changed      bool
}

func newFakeTmux(clients ...tmuxClient) *fakeTmux {
	return &fakeTmux{
		clients:    clients,
		panes:      []fakePane{{id: "%1", window: "@2"}, {id: "%2", window: "@2"}},
		activePane: "%2",
		windowsOut: "$1\t@1\tdistract\n$1\t@2\ttarget",
	}
}

func (f *fakeTmux) windowOfPane(pane string) string {
	for _, p := range f.panes {
		if p.id == pane {
			return p.window
		}
	}
	return ""
}

func (f *fakeTmux) run(ctx context.Context, path string, args []string) (string, error) {
	joined := strings.Join(args, " ")
	f.ops = append(f.ops, joined)
	cmd := args[0]
	switch cmd {
	case "list-windows":
		return f.windowsOut, nil
	case "list-panes":
		withSession := strings.Contains(joined, "#{session_id}")
		var lines []string
		for _, p := range f.panes {
			if p.window != "@2" {
				continue
			}
			dead := "0"
			active := "0"
			if f.activePane == p.id {
				active = "1"
			}
			if withSession {
				lines = append(lines, fmt.Sprintf("%s\t%s\t%s\t$1\t@2", p.id, dead, active))
			} else {
				lines = append(lines, fmt.Sprintf("%s\t%s\t%s", p.id, dead, active))
			}
		}
		return strings.Join(lines, "\n"), nil
	case "list-clients":
		if f.listErr != nil {
			return "", f.listErr
		}
		if f.changed && f.listAfterOps != nil {
			return "", f.listAfterOps
		}
		var lines []string
		for _, c := range f.clients {
			lines = append(lines, fmt.Sprintf("%s\t%s\t%s\t%s\t%s", c.Name, c.Session, c.Window, c.Pane, c.TTY))
		}
		return strings.Join(lines, "\n"), nil
	case "switch-client":
		if f.failSwitch {
			return "", errors.New("switch failed")
		}
		name := ""
		target := ""
		for i := 1; i < len(args); i++ {
			if args[i] == "-c" && i+1 < len(args) {
				name = args[i+1]
			}
			if args[i] == "-t" && i+1 < len(args) {
				target = args[i+1]
			}
		}
		if !strings.HasSuffix(target, ":@2") {
			return "", errors.New("unexpected target " + target)
		}
		if !f.ignoreSwitch {
			for i := range f.clients {
				if f.clients[i].Name == name {
					f.clients[i].Session = "$1"
					f.clients[i].Window = "@2"
					if f.windowOfPane(f.activePane) == "@2" {
						f.clients[i].Pane = f.activePane
					}
				}
			}
		}
		f.changed = true
		return "", nil
	case "select-pane":
		if f.failSelect {
			return "", errors.New("select failed")
		}
		target := ""
		for i := 1; i < len(args); i++ {
			if args[i] == "-t" && i+1 < len(args) {
				target = args[i+1]
			}
		}
		if f.windowOfPane(target) == "" {
			return "", errors.New("no such pane")
		}
		f.activePane = target
		for i := range f.clients {
			if f.clients[i].Window == f.windowOfPane(target) {
				f.clients[i].Pane = target
			}
		}
		f.changed = true
		return "", nil
	}
	return "", fmt.Errorf("unexpected tmux command %s", joined)
}

func targetItem() *HistoryItem {
	return &HistoryItem{EventID: "ev-1", ProjectAlias: "proj", WindowID: 99, WindowPID: 4242,
		Tmux: &TmuxTarget{Server: "default", Session: "$1", Window: "@2", Pane: "%1"}}
}

func hasOp(ops []string, prefix string) bool {
	for _, op := range ops {
		if strings.HasPrefix(op, prefix) {
			return true
		}
	}
	return false
}

func codedCode(err error) string {
	var ce *protocol.CodedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func TestJumpSingleClientAutoSelectionAndOrdering(t *testing.T) {
	client := &fakeCaller{termPid: 4242}
	tm := newFakeTmux(tmuxClient{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9", TTY: "/dev/ttys001"})
	m := newTestManager(t, client, tm.run)
	res, err := m.jump(context.Background(), targetItem())
	if err != nil {
		t.Fatal(err)
	}
	if res["jumped"] != true || res["client"] != "/dev/ttys001" || res["tmuxChanged"] != true || res["zeroClientCompatibility"] != false {
		t.Fatalf("unexpected result: %#v", res)
	}
	cs, _ := res["clientState"].(map[string]any)
	if cs["sessionId"] != "$1" || cs["windowId"] != "@2" || cs["paneId"] != "%1" {
		t.Fatalf("unexpected client state: %#v", res["clientState"])
	}
	if client.focusCalls != 1 || client.focusedID != 99 {
		t.Fatalf("focus not confirmed: calls=%d id=%d", client.focusCalls, client.focusedID)
	}
	sw := -1
	insp := -1
	sel := -1
	foc := -1
	for i, op := range tm.ops {
		switch {
		case strings.HasPrefix(op, "switch-client"):
			sw = i
		case strings.HasPrefix(op, "list-windows") || strings.HasPrefix(op, "list-panes") || strings.HasPrefix(op, "list-clients"):
			if insp == -1 {
				insp = i
			}
		case strings.HasPrefix(op, "select-pane"):
			sel = i
		}
	}
	// terminal verify must happen before first write
	if client.inspectCalls < 2 {
		t.Fatalf("expected pre-write and post-write terminal inspect, got %d", client.inspectCalls)
	}
	if sw == -1 || sel == -1 || sw > sel {
		t.Fatalf("expected switch-client before select-pane, ops=%v", tm.ops)
	}
	if !strings.Contains(tm.ops[sw], "/dev/ttys001") || !strings.Contains(tm.ops[sw], "$1:@2") {
		t.Fatalf("switch-client args unexpected: %s", tm.ops[sw])
	}
	_ = insp
	_ = foc
	// list-clients is called twice: before and after writes.
	listCalls := 0
	for _, op := range tm.ops {
		if strings.HasPrefix(op, "list-clients") {
			listCalls++
		}
	}
	if listCalls != 2 {
		t.Fatalf("expected two list-clients calls, got %d: %v", listCalls, tm.ops)
	}
}

func TestJumpExplicitClientAmongMultiple(t *testing.T) {
	client := &fakeCaller{termPid: 4242}
	tm := newFakeTmux(
		tmuxClient{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9", TTY: "/dev/ttys001"},
		tmuxClient{Name: "/dev/ttys002", Session: "$1", Window: "@1", Pane: "%9", TTY: "/dev/ttys002"},
	)
	m := newTestManager(t, client, tm.run)
	item := targetItem()
	item.Tmux.Client = "/dev/ttys002"
	res, err := m.jump(context.Background(), item)
	if err != nil {
		t.Fatal(err)
	}
	if res["client"] != "/dev/ttys002" {
		t.Fatalf("wrong client selected: %#v", res)
	}
	if !hasOp(tm.ops, "switch-client -c /dev/ttys002") {
		t.Fatalf("expected switch for explicit client: %v", tm.ops)
	}
}

func TestJumpRejectsBeforeWrites(t *testing.T) {
	cases := []struct {
		name     string
		clients  []tmuxClient
		explicit string
		client   *fakeCaller
		setup    func(*fakeTmux)
		wantCode string
	}{
		{
			name: "ambiguous multiple clients",
			clients: []tmuxClient{
				{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9", TTY: "/dev/ttys001"},
				{Name: "/dev/ttys002", Session: "$1", Window: "@1", Pane: "%9", TTY: "/dev/ttys002"},
			},
			client:   &fakeCaller{termPid: 4242},
			wantCode: "AMBIGUOUS_TMUX_CLIENT",
		},
		{
			name:     "explicit client gone",
			clients:  []tmuxClient{{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9"}},
			explicit: "/dev/ttys999",
			client:   &fakeCaller{termPid: 4242},
			wantCode: "TMUX_CLIENT_GONE",
		},
		{
			name:     "list clients failure",
			client:   &fakeCaller{termPid: 4242},
			setup:    func(tm *fakeTmux) { tm.listErr = errors.New("server unavailable") },
			wantCode: "TMUX_CLIENT_QUERY_FAILED",
		},
		{
			name:     "terminal window closed",
			clients:  []tmuxClient{{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9"}},
			client:   &fakeCaller{termPid: 4242, termGone: true},
			wantCode: "TERMINAL_WINDOW_GONE",
		},
		{
			name:     "terminal pid mismatch",
			clients:  []tmuxClient{{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9"}},
			client:   &fakeCaller{termPid: 7777},
			wantCode: "WINDOW_IDENTITY_MISMATCH",
		},
		{
			name:    "pane gone",
			clients: []tmuxClient{{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9"}},
			client:  &fakeCaller{termPid: 4242},
			setup: func(tm *fakeTmux) {
				tm.panes = []fakePane{{id: "%2", window: "@2"}}
				tm.activePane = "%2"
			},
			wantCode: "TMUX_PANE_GONE",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tm := newFakeTmux(tc.clients...)
			if tc.setup != nil {
				tc.setup(tm)
			}
			m := newTestManager(t, tc.client, tm.run)
			item := targetItem()
			item.Tmux.Client = tc.explicit
			_, err := m.jump(context.Background(), item)
			if codedCode(err) != tc.wantCode {
				t.Fatalf("want %s, got %v", tc.wantCode, err)
			}
			for _, op := range tm.ops {
				if strings.HasPrefix(op, "switch-client") || strings.HasPrefix(op, "select-pane") {
					t.Fatalf("write happened before rejection: %v", tm.ops)
				}
			}
			if tc.client.focusCalls != 0 {
				t.Fatalf("focus occurred on rejection")
			}
			if tc.client.inspectCalls > 1 {
				t.Fatalf("expected at most one pre-write inspect, got %d", tc.client.inspectCalls)
			}
		})
	}
}

func TestJumpZeroClientCompatibility(t *testing.T) {
	client := &fakeCaller{termPid: 4242}
	tm := newFakeTmux()
	m := newTestManager(t, client, tm.run)
	res, err := m.jump(context.Background(), targetItem())
	if err != nil {
		t.Fatal(err)
	}
	if res["zeroClientCompatibility"] != true || res["tmuxChanged"] != false {
		t.Fatalf("unexpected zero-client result: %#v", res)
	}
	if hasOp(tm.ops, "switch-client") {
		t.Fatalf("zero clients must not call switch-client: %v", tm.ops)
	}
	if !hasOp(tm.ops, "select-pane -t %1") {
		t.Fatalf("zero clients should still select target pane: %v", tm.ops)
	}
	if client.focusCalls != 1 {
		t.Fatalf("focus not called")
	}
}

func TestJumpPostWriteFailuresReportChanges(t *testing.T) {
	t.Run("select pane fails after switch", func(t *testing.T) {
		client := &fakeCaller{termPid: 4242}
		tm := newFakeTmux(tmuxClient{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9"})
		tm.failSelect = true
		m := newTestManager(t, client, tm.run)
		_, err := m.jump(context.Background(), targetItem())
		if codedCode(err) != "TMUX_SELECT_PANE_FAILED" {
			t.Fatalf("want TMUX_SELECT_PANE_FAILED, got %v", err)
		}
		ce, _ := err.(*protocol.CodedError)
		changed, _ := ce.Data["changed"].(map[string]any)
		if changed["switched"] != true || changed["selectedPane"] != false {
			t.Fatalf("partial change not reported: %#v", ce.Data)
		}
		if client.focusCalls != 0 {
			t.Fatal("focus should not occur after failed pane selection")
		}
	})
	t.Run("client state mismatch after writes", func(t *testing.T) {
		client := &fakeCaller{termPid: 4242}
		tm := newFakeTmux(tmuxClient{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9"})
		tm.ignoreSwitch = true
		m := newTestManager(t, client, tm.run)
		_, err := m.jump(context.Background(), targetItem())
		if codedCode(err) != "TMUX_STATE_MISMATCH" {
			t.Fatalf("want TMUX_STATE_MISMATCH, got %v", err)
		}
		if client.focusCalls != 0 {
			t.Fatal("focus should not occur when client readback mismatches")
		}
	})
	t.Run("terminal disappears after tmux write", func(t *testing.T) {
		client := &fakeCaller{termPid: 4242, goneAfter: 1}
		tm := newFakeTmux(tmuxClient{Name: "/dev/ttys001", Session: "$1", Window: "@1", Pane: "%9"})
		m := newTestManager(t, client, tm.run)
		_, err := m.jump(context.Background(), targetItem())
		if codedCode(err) != "TERMINAL_WINDOW_GONE" {
			t.Fatalf("want TERMINAL_WINDOW_GONE, got %v", err)
		}
		ce, _ := err.(*protocol.CodedError)
		if ce.Data == nil || ce.Data["changed"] == nil {
			t.Fatalf("expected changed data: %#v", ce.Data)
		}
		if client.focusCalls != 0 {
			t.Fatal("focus should not occur when terminal disappeared")
		}
	})
}
