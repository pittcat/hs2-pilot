package devcfg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

const versionCapacity = 5

var versionIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)

type versionIndexItem struct {
	BuildID    string `json:"buildId"`
	VerifiedAt string `json:"verifiedAt"`
	Bytes      int64  `json:"bytes"`
	SHA256     string `json:"sha256"`
}

type versionIndex struct {
	SchemaVersion   int                `json:"schemaVersion"`
	Capacity        int                `json:"capacity"`
	ActiveBuildID   string             `json:"activeBuildId"`
	PreviousBuildID string             `json:"previousBuildId"`
	Items           []versionIndexItem `json:"items"`
}

type versionMetadata struct {
	BuildID    string `json:"buildId"`
	VerifiedAt string `json:"verifiedAt"`
	Bytes      int64  `json:"bytes"`
	SHA256     string `json:"sha256"`
}

func (m *Manager) versionsRoot() string {
	return filepath.Join(m.Cfg.DevTestConfigDir, "versions")
}

func safeVersionID(id string) bool {
	return versionIDRe.MatchString(id) && id != "." && id != ".." && !strings.Contains(id, "..")
}

func readVersionIndex(root string) (*versionIndex, error) {
	p := filepath.Join(root, "index.json")
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return &versionIndex{SchemaVersion: 1, Capacity: versionCapacity, Items: []versionIndexItem{}}, nil
		}
		return nil, protocol.E("VERSION_STORE_UNREADABLE", "cannot read versions index.json: "+err.Error(), "inspect versions directory permissions")
	}
	var idx versionIndex
	if err := json.Unmarshal(b, &idx); err != nil || idx.SchemaVersion != 1 {
		return nil, protocol.E("VERSION_STORE_CORRUPT", "versions/index.json is malformed or has unsupported schemaVersion", "restore or archive versions/index.json manually; running bundle is untouched")
	}
	if idx.Capacity <= 0 || idx.Capacity > 50 {
		return nil, protocol.E("VERSION_STORE_CORRUPT", "versions/index.json capacity out of range", "repair versions/index.json manually")
	}
	seen := map[string]bool{}
	for _, it := range idx.Items {
		if !safeVersionID(it.BuildID) || seen[it.BuildID] {
			return nil, protocol.E("VERSION_STORE_CORRUPT", "versions/index.json contains invalid or duplicate buildId", "repair versions/index.json manually")
		}
		seen[it.BuildID] = true
	}
	return &idx, nil
}

func writeVersionIndex(root string, idx *versionIndex) error {
	b, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return config.AtomicWrite(filepath.Join(root, "index.json"), append(b, '\n'), 0600)
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// pruneIndex keeps newest-first items within capacity while always protecting active and rollback-previous versions.
func pruneIndex(items []versionIndexItem, activeID, prevID string, capacity int) ([]versionIndexItem, []string) {
	protected := map[string]bool{}
	if safeVersionID(activeID) {
		protected[activeID] = true
	}
	if safeVersionID(prevID) {
		protected[prevID] = true
	}
	protectedCount := 0
	for id := range protected {
		for _, it := range items {
			if it.BuildID == id {
				protectedCount++
				break
			}
		}
	}
	nonProtectedBudget := capacity - protectedCount
	if nonProtectedBudget < 0 {
		nonProtectedBudget = 0
	}
	var kept []versionIndexItem
	var keptIDs []string
	nonProtUsed := 0
	for _, it := range items {
		if protected[it.BuildID] || nonProtUsed < nonProtectedBudget {
			kept = append(kept, it)
			keptIDs = append(keptIDs, it.BuildID)
			if !protected[it.BuildID] {
				nonProtUsed++
			}
		}
	}
	keepSet := map[string]bool{}
	for _, id := range keptIDs {
		keepSet[id] = true
	}
	var dropped []string
	for _, it := range items {
		if !keepSet[it.BuildID] {
			dropped = append(dropped, it.BuildID)
		}
	}
	return kept, dropped
}

func (m *Manager) commitVerifiedVersion(buildID, srcBundle, prevRunningBuildID string, isRollback bool) error {
	if !safeVersionID(buildID) {
		return errors.New("unsafe buildId for version store")
	}
	root := m.versionsRoot()
	if err := config.EnsurePrivateDir(root); err != nil {
		return err
	}
	// Serialize version store updates.
	m.evMu.Lock()
	defer m.evMu.Unlock()

	idx, err := readVersionIndex(root)
	if err != nil {
		return err
	}
	now := time.Now().Format(time.RFC3339)

	if isRollback {
		// Update active/previous markers in index; version files already exist.
		found := false
		for i := range idx.Items {
			if idx.Items[i].BuildID == buildID {
				found = true
			}
		}
		if !found {
			return errors.New("rollback target missing from version index after verification")
		}
		idx.ActiveBuildID = buildID
		if prevRunningBuildID != "" && prevRunningBuildID != buildID {
			idx.PreviousBuildID = prevRunningBuildID
		}
		return writeVersionIndex(root, idx)
	}

	// Normal verified reload: persist immutable version files, then commit index.
	bundleData, err := os.ReadFile(srcBundle)
	if err != nil {
		return err
	}
	sum := sha256Hex(bundleData)
	verifiedAt := now

	// Keep original verifiedAt when re-verifying same buildId.
	for _, it := range idx.Items {
		if it.BuildID == buildID {
			verifiedAt = it.VerifiedAt
		}
	}
	verDir := filepath.Join(root, buildID)
	if err := config.EnsurePrivateDir(verDir); err != nil {
		return err
	}
	if err := config.AtomicWrite(filepath.Join(verDir, "bundle.js"), bundleData, 0600); err != nil {
		return err
	}
	if mapData, merr := os.ReadFile(srcBundle + ".map"); merr == nil {
		if err := config.AtomicWrite(filepath.Join(verDir, "bundle.js.map"), mapData, 0600); err != nil {
			return err
		}
	} else if os.IsNotExist(merr) {
		_ = os.Remove(filepath.Join(verDir, "bundle.js.map"))
	}
	meta := versionMetadata{BuildID: buildID, VerifiedAt: verifiedAt, Bytes: int64(len(bundleData)), SHA256: sum}
	mb, _ := json.MarshalIndent(meta, "", "  ")
	if err := config.AtomicWrite(filepath.Join(verDir, "metadata.json"), append(mb, '\n'), 0600); err != nil {
		return err
	}

	items := []versionIndexItem{{BuildID: buildID, VerifiedAt: verifiedAt, Bytes: int64(len(bundleData)), SHA256: sum}}
	for _, it := range idx.Items {
		if it.BuildID != buildID {
			items = append(items, it)
		}
	}
	idx.ActiveBuildID = buildID
	if prevRunningBuildID != "" && prevRunningBuildID != buildID {
		idx.PreviousBuildID = prevRunningBuildID
	}

	kept, dropped := pruneIndex(items, idx.ActiveBuildID, idx.PreviousBuildID, idx.Capacity)
	for _, dropID := range dropped {
		if safeVersionID(dropID) && dropID != idx.ActiveBuildID && dropID != idx.PreviousBuildID {
			_ = os.RemoveAll(filepath.Join(root, dropID))
		}
	}
	idx.Items = kept
	return writeVersionIndex(root, idx)
}

func (m *Manager) Versions(ctx context.Context) (map[string]any, error) {
	if !m.Cfg.DevEnabled {
		return nil, protocol.E("DEV_DISABLED", "dev versions disabled in config", "set devEnabled=true and restart service")
	}
	m.evMu.Lock()
	defer m.evMu.Unlock()
	root := m.versionsRoot()
	idx, err := readVersionIndex(root)
	if err != nil {
		return nil, err
	}
	activeID := idx.ActiveBuildID
	// Prefer live runtime buildId when reachable, fall back to recorded activeBuildId.
	if st, err := m.fetchStatus(ctx); err == nil && st != nil && st.BuildID != nil && *st.BuildID != "" {
		activeID = *st.BuildID
	}
	items := make([]map[string]any, 0, len(idx.Items))
	for _, it := range idx.Items {
		items = append(items, map[string]any{
			"buildId": it.BuildID, "verifiedAt": it.VerifiedAt,
			"active":   it.BuildID == activeID && activeID != "",
			"previous": it.BuildID == idx.PreviousBuildID && it.BuildID != activeID,
			"bytes":    it.Bytes,
		})
	}
	return map[string]any{"items": items, "capacity": idx.Capacity}, nil
}

func (m *Manager) verifyVersionOnDisk(root string, meta versionMetadata) error {
	verDir := filepath.Join(root, meta.BuildID)
	bPath := filepath.Join(verDir, "bundle.js")
	fi, err := os.Lstat(bPath)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return protocol.E("VERSION_PACKAGE_MISSING", "version bundle missing or not a regular file for "+meta.BuildID, "choose another verified buildId from dev versions")
	}
	data, err := os.ReadFile(bPath)
	if err != nil {
		return protocol.E("VERSION_PACKAGE_MISSING", "cannot read version bundle: "+err.Error(), "")
	}
	if int64(len(data)) != meta.Bytes || sha256Hex(data) != meta.SHA256 {
		return protocol.E("VERSION_PACKAGE_CORRUPT", "version bundle hash/size does not match verified metadata; refusing to deploy tampered or corrupted version", "rebuild and reload a fresh verified candidate")
	}
	return nil
}

func (m *Manager) Rollback(ctx context.Context, buildID string) (map[string]any, error) {
	if !m.Cfg.DevEnabled {
		return nil, protocol.E("DEV_DISABLED", "dev rollback disabled in config", "set devEnabled=true and restart service")
	}
	if !safeVersionID(buildID) {
		return nil, protocol.E("INVALID_ARGUMENT", "buildId has invalid format", "")
	}
	_, active, prev, err := m.validatePaths()
	if err != nil {
		return nil, protocol.E("INVALID_CONFIG", err.Error(), "check devTestConfigDir")
	}

	// Lock store against concurrent commits/exports while reading target metadata (release before slow bridge poll? Keep brief lock only for read+index snapshot).
	m.evMu.Lock()
	root := m.versionsRoot()
	idx, rerr := readVersionIndex(root)
	if rerr != nil {
		m.evMu.Unlock()
		return nil, rerr
	}
	var target *versionMetadata
	inIndex := false
	for _, it := range idx.Items {
		if it.BuildID == buildID {
			inIndex = true
		}
	}
	metaBytes, merr := os.ReadFile(filepath.Join(root, buildID, "metadata.json"))
	if merr == nil {
		var meta versionMetadata
		if json.Unmarshal(metaBytes, &meta) == nil && meta.BuildID == buildID {
			target = &meta
		}
	}
	m.evMu.Unlock()

	if target == nil || !inIndex {
		// Distinguish corrupted metadata from absent version.
		if _, serr := os.Stat(filepath.Join(root, buildID)); serr == nil {
			return nil, protocol.E("VERSION_METADATA_CORRUPT", "metadata.json for version is missing or malformed", "running bundle is untouched; select another version via dev versions")
		}
		return nil, protocol.E("VERSION_NOT_FOUND", "buildId is not a verified version in the local version store", "only versions verified by a successful dev reload can be rolled back; list them with hs2-pilot dev versions")
	}
	if err := m.verifyVersionOnDisk(root, *target); err != nil {
		return nil, err // current active and running bundle untouched
	}
	verBundle := filepath.Join(root, buildID, "bundle.js")
	syntaxErr, serr := m.syntaxCheck(ctx, verBundle)
	if serr != nil {
		return nil, &protocol.CodedError{Code: "VERSION_PACKAGE_CORRUPT", Message: "version bundle failed syntax check; current bundle untouched", Data: map[string]any{"detail": syntaxErr, "runningUnchanged": true}}
	}

	res, err := m.deployAndVerify(ctx, verBundle, active, prev, buildID, true)
	if err != nil {
		ce := &protocol.CodedError{}
		if errors.As(err, &ce) {
			data := map[string]any{"rolledBack": false, "targetBuildId": buildID}
			for k, v := range ce.Data {
				data[k] = v
			}
			if ce.Code == "RELOAD_TIMEOUT" || ce.Code == "IPC_UNREACHABLE" {
				data["outcomeUnknown"] = true
				ce.Data = data
				ce.Message = ce.Message + "; rollback write outcome may be unknown — read back dev status before retrying, never blind-retry"
			} else {
				ce.Data = data
			}
		}
		return nil, err
	}
	fromBuildID, _ := res["previousBuildId"].(string)
	return map[string]any{
		"rolledBack": true, "fromBuildId": fromBuildID, "buildId": buildID,
		"previousBuildId": fromBuildID, "runtimeId": res["runtimeId"], "verifiedWindowQuery": res["verifiedWindowQuery"],
	}, nil
}
