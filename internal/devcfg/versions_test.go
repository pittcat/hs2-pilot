package devcfg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

var embedBidRe = regexp.MustCompile(`BUILD_ID:([A-Za-z0-9._-]+)`)

type simHS2 struct {
	dir       string
	runtimeID string
	seq       int
	stage     string
	buildID   string
	ready     bool
}

func (s *simHS2) caller() Caller {
	return &recordingCaller{fn: func(op string, args map[string]any) any {
		switch op {
		case "config.reload":
			s.seq++
			s.runtimeID = "rt-sim-" + strconvItoa(s.seq)
			b, _ := os.ReadFile(filepath.Join(s.dir, "bundle.js"))
			content := string(b)
			if strings.Contains(content, "RUNTIME_FAIL") {
				s.stage = "runtime_error"
				s.ready = false
				return map[string]any{"scheduled": true}
			}
			m := embedBidRe.FindStringSubmatch(content)
			if m != nil {
				s.buildID = m[1]
			}
			s.stage = "ready"
			s.ready = true
			return map[string]any{"scheduled": true}
		case "dev.status":
			bid := s.buildID
			return map[string]any{"status": map[string]any{
				"runtimeId": s.runtimeID, "buildId": &bid, "ready": s.ready, "stage": s.stage, "events": []any{},
			}}
		case "window.list":
			return []any{map[string]any{"id": 1}}
		}
		return map[string]any{}
	}}
}

func setupVersionManager(t *testing.T) (*Manager, string, string) {
	t.Helper()
	root := t.TempDir()
	proj := filepath.Join(root, "project")
	testDir := filepath.Join(root, "testcfg")
	os.MkdirAll(filepath.Join(proj, "dist"), 0700)
	os.MkdirAll(testDir, 0700)
	m := &Manager{
		Cfg: config.Config{
			DevEnabled: true, DevProjectDir: proj, DevTestConfigDir: testDir,
			DevCandidatePath: filepath.Join(proj, "dist", "bundle.js"), DevEntry: "src/bundle.ts",
		},
	}
	sim := &simHS2{dir: testDir, runtimeID: "rt-sim-0", stage: "ready", ready: true}
	bid0 := "b-seed"
	sim.buildID = bid0
	// Seed active bundle as if loaded initially (not yet in version store).
	seedJS := "globalThis.__bid = 'BUILD_ID:" + bid0 + "';\n"
	os.WriteFile(filepath.Join(testDir, "bundle.js"), []byte(seedJS), 0600)
	m.Caller = sim.caller()
	return m, sim.buildID, seedJS
}

func writeCandidate(t *testing.T, m *Manager, buildID string, extra string) string {
	t.Helper()
	js := "globalThis.__bid = 'BUILD_ID:" + buildID + "';\n" + extra + "\n"
	if err := os.WriteFile(m.Cfg.DevCandidatePath, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.Cfg.DevCandidatePath+".map", []byte(`{"version":3,"sources":["src/bundle.ts"],"mappings":"AAAA"}`), 0600); err != nil {
		t.Fatal(err)
	}
	return js
}

func TestVersionStoreVerifiedOnlyCapacityAndPruningProtection(t *testing.T) {
	m, seedBID, _ := setupVersionManager(t)
	ctx := context.Background()

	// Unloaded initial seed bundle is NOT listed before a verified reload.
	vs, err := m.Versions(ctx)
	if err != nil || len(vs["items"].([]map[string]any)) != 0 || vs["capacity"] != 5 {
		t.Fatalf("unverified initial version must not be listed: %+v err=%v", vs, err)
	}

	// Failed reload does not commit version and auto-restores running bundle.
	writeCandidate(t, m, "b-bad", "RUNTIME_FAIL")
	if _, err := m.Reload(ctx, "b-bad"); err == nil {
		t.Fatal("expected runtime failure reload error")
	}
	vsAfterBad, _ := m.Versions(ctx)
	if len(vsAfterBad["items"].([]map[string]any)) != 0 {
		t.Fatalf("failed reload version must not be committed: %+v", vsAfterBad)
	}

	// 8 verified reloads -> capacity 5, active/previous flags, old dirs pruned.
	for i := 1; i <= 8; i++ {
		bid := "b-v" + strconvItoa(i)
		writeCandidate(t, m, bid, "")
		res, err := m.Reload(ctx, bid)
		if err != nil {
			t.Fatalf("reload %s failed: %v", bid, err)
		}
		if res["versionStored"] != true {
			t.Fatalf("versionStored expected true: %+v", res)
		}
	}
	vs, err = m.Versions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	items := vs["items"].([]map[string]any)
	if len(items) != 5 {
		t.Fatalf("expected 5 retained versions, got %d: %+v", len(items), items)
	}
	if items[0]["buildId"] != "b-v8" || items[0]["active"] != true || items[1]["buildId"] != "b-v7" || items[1]["previous"] != true {
		t.Fatalf("active/previous flags wrong: %+v", items[:2])
	}
	root := m.versionsRoot()
	for _, gone := range []string{"b-v1", "b-v2", "b-v3", "b-bad", seedBID} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Fatalf("pruned or unverified version dir should not exist: %s", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "b-v8", "bundle.js.map")); err != nil {
		t.Fatal("source map should be stored alongside version bundle")
	}
	for _, it := range items {
		bid := it["buildId"].(string)
		if fi, err := os.Stat(filepath.Join(root, bid, "metadata.json")); err != nil || fi.Mode().Perm() != 0600 {
			t.Fatalf("metadata permissions wrong for %s: %v %v", bid, fi, err)
		}
	}

	// Rollback to a verified earlier version.
	rtBefore := mustFetchRT(t, m, ctx)
	rb, err := m.Rollback(ctx, "b-v5")
	if err != nil {
		t.Fatalf("rollback failed: %v", err)
	}
	if rb["rolledBack"] != true || rb["fromBuildId"] != "b-v8" || rb["buildId"] != "b-v5" || rb["previousBuildId"] != "b-v8" || rb["verifiedWindowQuery"] != true {
		t.Fatalf("rollback output mismatch: %+v", rb)
	}
	if rb["runtimeId"] == rtBefore || rb["runtimeId"] == "" {
		t.Fatal("rollback must verify a new runtimeId")
	}
	activeBytes, _ := os.ReadFile(filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js"))
	if !strings.Contains(string(activeBytes), "BUILD_ID:b-v5") {
		t.Fatalf("active bundle on disk is not rollback target: %s", activeBytes)
	}
	vs, _ = m.Versions(ctx)
	items = vs["items"].([]map[string]any)
	byID := map[string]map[string]any{}
	for _, it := range items {
		byID[it["buildId"].(string)] = it
	}
	if byID["b-v5"]["active"] != true || byID["b-v8"]["previous"] != true {
		t.Fatalf("versions active/previous after rollback wrong: %+v", items)
	}

	// Missing version / invalid id rejected without touching active bundle.
	beforeActive, _ := os.ReadFile(filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js"))
	if _, err := m.Rollback(ctx, "b-pruned-away"); codedIs(err, "VERSION_NOT_FOUND") == false {
		t.Fatalf("expected VERSION_NOT_FOUND, got %v", err)
	}
	if _, err := m.Rollback(ctx, "../etc/passwd"); codedIs(err, "INVALID_ARGUMENT") == false {
		t.Fatalf("expected INVALID_ARGUMENT, got %v", err)
	}
	afterActive, _ := os.ReadFile(filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js"))
	if string(beforeActive) != string(afterActive) {
		t.Fatal("rejected rollback modified active bundle")
	}

	// Tampered version bundle fails hash check before touching running bundle.
	vbPath := filepath.Join(root, "b-v4", "bundle.js")
	vbOrig, _ := os.ReadFile(vbPath)
	os.WriteFile(vbPath, append(vbOrig, []byte("//tampered\n")...), 0600)
	if _, err := m.Rollback(ctx, "b-v4"); !codedIs(err, "VERSION_PACKAGE_CORRUPT") {
		t.Fatalf("expected VERSION_PACKAGE_CORRUPT for tampered bundle, got %v", err)
	}
	os.WriteFile(vbPath, vbOrig, 0600) // restore tampered file for later cleanup; not needed further
	afterActive2, _ := os.ReadFile(filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js"))
	if string(beforeActive) != string(afterActive2) {
		t.Fatal("tampered version rollback modified active bundle")
	}

	// Corrupted per-version metadata fails explicitly without touching running bundle.
	metaPath := filepath.Join(root, "b-v4", "metadata.json")
	os.WriteFile(metaPath, []byte("{broken json"), 0600)
	if _, err := m.Rollback(ctx, "b-v4"); !codedIs(err, "VERSION_METADATA_CORRUPT") {
		t.Fatalf("expected VERSION_METADATA_CORRUPT, got %v", err)
	}

	// Corrupted index.json fails explicitly and is not overwritten.
	idxPath := filepath.Join(root, "index.json")
	idxOrig, _ := os.ReadFile(idxPath)
	os.WriteFile(idxPath, []byte("{not-json"), 0600)
	if _, err := m.Versions(ctx); !codedIs(err, "VERSION_STORE_CORRUPT") {
		t.Fatalf("Versions expected VERSION_STORE_CORRUPT, got %v", err)
	}
	if _, err := m.Rollback(ctx, "b-v5"); !codedIs(err, "VERSION_STORE_CORRUPT") {
		t.Fatalf("Rollback expected VERSION_STORE_CORRUPT, got %v", err)
	}
	stillBad, _ := os.ReadFile(idxPath)
	if string(stillBad) != "{not-json" {
		t.Fatal("corrupt index.json was silently overwritten")
	}
	os.WriteFile(idxPath, idxOrig, 0600)
	afterActive3, _ := os.ReadFile(filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js"))
	if string(beforeActive) != string(afterActive3) {
		t.Fatal("index corruption affected active bundle")
	}
}

func TestPruneIndexProtectsOldActiveAndPrevious(t *testing.T) {
	var items []versionIndexItem
	// Newest first: n1..n6 then protected active/previous at positions 8 and 9 (oldest).
	for i := 1; i <= 9; i++ {
		items = append(items, versionIndexItem{BuildID: "b-" + strconvItoa(i)})
	}
	kept, dropped := pruneIndex(items, "b-8", "b-9", 5)
	if len(kept) != 5 || len(dropped) != 4 {
		t.Fatalf("kept/dropped count wrong: %+v %v", kept, dropped)
	}
	found8, found9 := false, false
	for _, k := range kept {
		if k.BuildID == "b-8" {
			found8 = true
		}
		if k.BuildID == "b-9" {
			found9 = true
		}
	}
	if !found8 || !found9 {
		t.Fatalf("protected active/previous versions were pruned: %+v", kept)
	}
}

func mustFetchRT(t *testing.T, m *Manager, ctx context.Context) string {
	t.Helper()
	st, err := m.fetchStatus(ctx)
	if err != nil || st == nil {
		t.Fatalf("fetchStatus failed: %v", err)
	}
	return st.RuntimeID
}

func codedIs(err error, code string) bool {
	var ce *protocol.CodedError
	return errors.As(err, &ce) && ce.Code == code
}
