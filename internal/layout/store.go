package layout

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
var principalRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

type WindowRecord struct {
	ID      int    `json:"id"`
	PID     int    `json:"pid"`
	App     string `json:"app,omitempty"`
	BundleID string `json:"bundleId,omitempty"`
	Original Rect  `json:"original"`
	Expected Rect  `json:"expected"`
}

type Candidate struct {
	ID       int    `json:"id"`
	PID      int    `json:"pid"`
	BundleID string `json:"bundleId"`
	Frame    Rect   `json:"frame"`
}

type HistoryEntry struct {
	At     time.Time      `json:"at"`
	Action string         `json:"action"`
	Detail map[string]any `json:"detail,omitempty"`
}

type Snapshot struct {
	Version         int                    `json:"version"`
	ID              string                 `json:"id"`
	Principal       string                 `json:"principal"`
	CreatedAt       time.Time              `json:"createdAt"`
	ExpiresAt       time.Time              `json:"expiresAt"`
	Status          string                 `json:"status"`
	OriginalFocusID int                    `json:"originalFocusId"`
	ScreenUUID      string                 `json:"screenUuid"`
	UsableFrame     Rect                   `json:"usableFrame"`
	TopologyHash    string                 `json:"topologyHash"`
	Windows         []WindowRecord         `json:"windows"`
	Candidates      map[string]Candidate   `json:"candidates,omitempty"`
	History         []HistoryEntry         `json:"history,omitempty"`
}

type Store struct {
	Dir string
}

func (s *Store) principalDir(principal string) (string, error) {
	if !principalRe.MatchString(principal) {
		return "", protocol.E("INVALID_ARGUMENT", "invalid principal name", "")
	}
	d := filepath.Join(s.Dir, "snapshots", principal)
	if err := config.EnsurePrivateDir(d); err != nil {
		return "", err
	}
	return d, nil
}

func NewSnapshotID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "snp_" + hex.EncodeToString(b)
}

func (s *Store) Save(snap *Snapshot) error {
	d, err := s.principalDir(snap.Principal)
	if err != nil {
		return err
	}
	if !idRe.MatchString(snap.ID) {
		return protocol.E("INVALID_ARGUMENT", "invalid snapshotId", "")
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return config.AtomicWrite(filepath.Join(d, snap.ID+".json"), append(data, '\n'), 0600)
}

func (s *Store) Load(principal, id string, checkExpiry bool) (*Snapshot, error) {
	d, err := s.principalDir(principal)
	if err != nil {
		return nil, err
	}
	if !idRe.MatchString(id) {
		return nil, protocol.E("INVALID_ARGUMENT", "invalid snapshotId format", "")
	}
	p := filepath.Join(d, id+".json")
	fi, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return nil, protocol.E("SNAPSHOT_NOT_FOUND", "snapshot does not exist for this identity", "list or create a snapshot with layout save")
	}
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 {
		return nil, protocol.E("PERMISSION_DENIED", "snapshot file permissions or type unsafe", "")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var snap Snapshot
	if err := protocol.DecodeStrict(data, &snap); err != nil {
		return nil, protocol.E("SNAPSHOT_CORRUPT", "snapshot file is not valid: "+err.Error(), "")
	}
	if snap.Principal != principal || snap.ID != id {
		return nil, protocol.E("PERMISSION_DENIED", "snapshot belongs to a different identity", "")
	}
	if checkExpiry && time.Now().After(snap.ExpiresAt) {
		return nil, protocol.E("SNAPSHOT_EXPIRED", "snapshot expired after 24 hours", "save a fresh snapshot")
	}
	return &snap, nil
}

func (s *Store) List(principal string) ([]*Snapshot, error) {
	d, err := s.principalDir(principal)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(d)
	if err != nil {
		return nil, err
	}
	var out []*Snapshot
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		id := e.Name()[:len(e.Name())-5]
		snap, lerr := s.Load(principal, id, false)
		if lerr == nil {
			out = append(out, snap)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func topologyDigest(items []map[string]any) string {
	type item struct {
		UUID  string `json:"uuid"`
		Frame Rect   `json:"frame"`
	}
	var list []item
	for _, m := range items {
		u, _ := m["uuid"].(string)
		r, err := rectFromMap(m["fullFrame"].(map[string]any))
		if err != nil {
			r, _ = rectFromMap(m["frame"].(map[string]any))
		}
		list = append(list, item{UUID: u, Frame: r})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].UUID < list[j].UUID })
	b, _ := json.Marshal(list)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
