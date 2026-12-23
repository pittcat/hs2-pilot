package notify

import (
	"context"
	"strings"
	"testing"

	"hs2-pilot/internal/config"
)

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
	// Shell metacharacters in client name are rejected before exec.
	badClient := Event{EventID: "ev-2", ProjectAlias: "p", WindowID: 5, Tmux: &TmuxTarget{Server: "default", Session: "$1", Window: "1", Pane: "%1", Client: "-x; touch /tmp/pwn"}}
	if err := m.validateEvent(&badClient); err == nil {
		t.Fatal("leading-dash client accepted")
	}

	switchCalled := false
	m.TmuxRunner = func(ctx context.Context, path string, args []string) (string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "switch-client") {
			switchCalled = true
		}
		switch {
		case strings.Contains(joined, "display-message -p -t $1"):
			return "$1", nil
		case strings.Contains(joined, "display-message -p -t %1") && strings.Contains(joined, "#{session_id}"):
			return "$1\t@2\t%1\t0", nil
		case strings.Contains(joined, "display-message -p -t %1") && strings.Contains(joined, "#{window_id}"):
			return "@2", nil
		case strings.Contains(joined, "list-clients"):
			return "/dev/ttys001\t$1\n/dev/ttys002\t$1", nil
		case strings.Contains(joined, "select-pane"):
			return "", nil
		}
		return "", nil
	}
	item := &HistoryItem{EventID: "e1", ProjectAlias: "p", WindowID: 99, WindowPID: 123, Tmux: &TmuxTarget{Server: "default", Session: "$1", Window: "@2", Pane: "%1"}}
	_, err = m.jump(context.Background(), item)
	if err == nil || !strings.Contains(err.Error(), "multiple tmux clients") || switchCalled {
		t.Fatalf("expected ambiguous client failure with no switch, got err=%v switch=%v", err, switchCalled)
	}
}
