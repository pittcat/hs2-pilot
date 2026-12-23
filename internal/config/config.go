package config

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"hs2-pilot/internal/policy"
	"hs2-pilot/internal/protocol"
)

const DefaultListenAddr = "127.0.0.1:17321"
const LaunchAgentLabel = "local.hs2-pilot.daemon"

type Credential struct {
	Name   string   `json:"name"`
	SHA256 string   `json:"sha256"`
	Scopes []string `json:"scopes"`
}

type CredentialFile struct {
	Version int          `json:"version"`
	Tokens  []Credential `json:"tokens"`
}

type Config struct {
	Version            int      `json:"version"`
	ListenAddr         string   `json:"listenAddr"`
	HS2Path            string   `json:"hs2Path"`
	LayoutEnabled      bool     `json:"layoutEnabled"`
	DevEnabled         bool     `json:"devEnabled"`
	NotifyEnabled      bool     `json:"notifyEnabled"`
	PreviewEnabled     bool     `json:"previewEnabled"`
	DevProjectDir      string   `json:"devProjectDir,omitempty"`
	DevCandidatePath   string   `json:"devCandidatePath,omitempty"`
	DevEntry           string   `json:"devEntry,omitempty"`
	DevTestConfigDir   string   `json:"devTestConfigDir,omitempty"`
	DevNodePath        string   `json:"devNodePath,omitempty"`
	DevBuildIDPrefix   string   `json:"devBuildIdPrefix,omitempty"`
	DevBuildCommand    []string `json:"devBuildCommand,omitempty"`
	DevToolsDir        string   `json:"devToolsDir,omitempty"`
	APIIndexPath       string   `json:"apiIndexPath,omitempty"`
	TmuxPath           string   `json:"tmuxPath,omitempty"`
	AllowedTmuxServers []string `json:"allowedTmuxServers,omitempty"`
	BrowserBundleIDs   []string `json:"browserBundleIds,omitempty"`
	TrustedOrigins     []string `json:"trustedOrigins,omitempty"`
}

func DefaultDir() (string, error) {
	if d := os.Getenv("HS2_PILOT_CONFIG_DIR"); d != "" {
		return filepath.Abs(d)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", "hs2-pilot"), nil
}

func TokenFilePath(dir, name string) string {
	return filepath.Join(dir, "credentials", name+".token")
}

func Load(dir string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return cfg, err
	}
	if err := protocol.DecodeStrict(data, &cfg); err != nil {
		return cfg, fmt.Errorf("decode config.json: %w", err)
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = DefaultListenAddr
	}
	return cfg, nil
}

func LoadOrDefault(dir string) Config {
	cfg, err := Load(dir)
	if err != nil {
		return Config{Version: 1, ListenAddr: DefaultListenAddr}
	}
	return cfg
}

func (c Config) URL() string {
	return "http://" + c.ListenAddr + "/mcp"
}

func (c Config) ValidateListenAddr() error {
	host, _, err := net.SplitHostPort(c.ListenAddr)
	if err != nil || host != "127.0.0.1" {
		return fmt.Errorf("listenAddr must use IPv4 loopback 127.0.0.1, got %q", c.ListenAddr)
	}
	return nil
}

func EnsurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return os.Chmod(path, 0700)
}

func AtomicWrite(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func Save(dir string, cfg Config) error {
	if err := cfg.ValidateListenAddr(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWrite(filepath.Join(dir, "config.json"), append(data, '\n'), 0600)
}

func LoadCredentials(dir string) (CredentialFile, error) {
	var cf CredentialFile
	data, err := os.ReadFile(filepath.Join(dir, "credentials.json"))
	if err != nil {
		return cf, err
	}
	if err := protocol.DecodeStrict(data, &cf); err != nil {
		return cf, err
	}
	return cf, nil
}

func SaveCredentials(dir string, cf CredentialFile) error {
	data, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWrite(filepath.Join(dir, "credentials.json"), append(data, '\n'), 0600)
}

func validName(name string) bool {
	ok, _ := regexp.MatchString(`^[A-Za-z0-9_-]{1,40}$`, name)
	return ok
}

func validScopes(scopes []string) error {
	allowed := map[string]bool{"inspect": true, "titles": true, "layout": true, "dev": true, "notify": true}
	if len(scopes) == 0 {
		return errors.New("at least one scope required")
	}
	for _, s := range scopes {
		if !allowed[s] {
			return fmt.Errorf("unknown scope %q", s)
		}
	}
	return nil
}

func CreateToken(dir, name string, scopes []string, overwrite bool) (string, error) {
	if !validName(name) {
		return "", errors.New("credential name must match [A-Za-z0-9_-]{1,40}")
	}
	if err := validScopes(scopes); err != nil {
		return "", err
	}
	cf, err := LoadCredentials(dir)
	if os.IsNotExist(err) {
		cf = CredentialFile{Version: 1}
	} else if err != nil {
		return "", err
	}
	idx := -1
	for i, c := range cf.Tokens {
		if c.Name == name {
			idx = i
		}
	}
	if idx >= 0 && !overwrite {
		return "", fmt.Errorf("credential %q already exists; pass --force to rotate", name)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	hashHex := hex.EncodeToString(sum[:])
	cred := Credential{Name: name, SHA256: hashHex, Scopes: scopes}
	if idx >= 0 {
		cf.Tokens[idx] = cred
	} else {
		cf.Tokens = append(cf.Tokens, cred)
	}
	sort.Slice(cf.Tokens, func(i, j int) bool { return cf.Tokens[i].Name < cf.Tokens[j].Name })
	if err := os.MkdirAll(filepath.Join(dir, "credentials"), 0700); err != nil {
		return "", err
	}
	if err := os.Chmod(filepath.Join(dir, "credentials"), 0700); err != nil {
		return "", err
	}
	if err := AtomicWrite(TokenFilePath(dir, name), []byte(token+"\n"), 0600); err != nil {
		return "", err
	}
	if err := SaveCredentials(dir, cf); err != nil {
		_ = os.Remove(TokenFilePath(dir, name))
		return "", err
	}
	return token, nil
}

func ReadTokenFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("token file %s permissions too open (want 0600)", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(data))
	if len(t) < 32 || len(t) > 256 || strings.ContainsAny(t, " \r\n\t") {
		return "", errors.New("token file content invalid")
	}
	return t, nil
}

func ResolvePrincipal(dir, presented string) (policy.Principal, bool) {
	cf, err := LoadCredentials(dir)
	if err != nil || presented == "" || len(presented) > 256 {
		return policy.Principal{}, false
	}
	sum := sha256.Sum256([]byte(presented))
	got := hex.EncodeToString(sum[:])
	found := false
	var out policy.Principal
	for _, c := range cf.Tokens {
		if subtle.ConstantTimeCompare([]byte(c.SHA256), []byte(got)) == 1 {
			out = policy.Principal{Name: c.Name, Scopes: append([]string(nil), c.Scopes...)}
			found = true
		}
	}
	return out, found
}

func DiscoverHS2(explicit string) (string, error) {
	candidate := explicit
	if candidate == "" {
		p, err := exec.LookPath("hs2")
		if err != nil {
			return "", errors.New("hs2 not found in PATH; install Hammerspoon 2 and run hs.ipc.installBinary()")
		}
		candidate = p
	}
	if filepath.Base(candidate) != "hs2" {
		return "", fmt.Errorf("refusing non-hs2 binary %q (legacy hs and Lua are not supported)", candidate)
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() || info.Mode()&0111 == 0 {
		return "", fmt.Errorf("hs2 binary not executable: %s", abs)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	if filepath.Base(resolved) != "hs2" {
		return "", fmt.Errorf("resolved hs2 binary has unexpected name: %s", resolved)
	}
	out, err := runVersion(resolved)
	if err != nil {
		return "", fmt.Errorf("verify %s failed: %w (%s)", resolved, err, strings.TrimSpace(out))
	}
	return resolved, nil
}

func runVersion(path string) (string, error) {
	cmd := exec.Command(path, "--version")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=en_US.UTF-8"}
	done := make(chan struct{})
	var out []byte
	var err error
	go func() {
		out, err = cmd.CombinedOutput()
		close(done)
	}()
	select {
	case <-done:
		s := strings.TrimSpace(string(out))
		if err == nil && (strings.HasPrefix(s, "hs2 ") || strings.Contains(s, "Hammerspoon 2")) {
			return s, nil
		}
		if err != nil {
			return s, err
		}
		return s, errors.New("unexpected --version output")
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		return "", errors.New("hs2 --version timed out")
	}
}

func Init(dir string) (Config, map[string]string, error) {
	if err := EnsurePrivateDir(dir); err != nil {
		return Config{}, nil, err
	}
	cfg, err := Load(dir)
	createdCfg := false
	if os.IsNotExist(err) {
		hs2Path, derr := DiscoverHS2("")
		if derr != nil {
			return Config{}, nil, derr
		}
		nodePath, _ := exec.LookPath("node")
		tmuxPath, _ := exec.LookPath("tmux")
		toolsDir := os.Getenv("HS2_PILOT_TOOLS_DIR")
		cfg = Config{
			Version:            1,
			ListenAddr:         DefaultListenAddr,
			HS2Path:            hs2Path,
			LayoutEnabled:      false,
			DevEnabled:         false,
			NotifyEnabled:      false,
			PreviewEnabled:     false,
			APIIndexPath:       filepath.Join(dir, "api-index.json"),
			DevNodePath:        nodePath,
			TmuxPath:           tmuxPath,
			AllowedTmuxServers: []string{"default"},
			BrowserBundleIDs:   []string{"com.google.Chrome", "com.apple.Safari", "company.thebrowser.Browser", "org.mozilla.firefox", "com.microsoft.edgemac", "company.thebrowser.dia"},
			DevToolsDir:        toolsDir,
		}
		if cfg.TmuxPath == "" {
			cfg.TmuxPath = "/usr/bin/tmux"
		}
		if err := Save(dir, cfg); err != nil {
			return cfg, nil, err
		}
		createdCfg = true
	} else if err != nil {
		return cfg, nil, err
	}
	cf, err := LoadCredentials(dir)
	if err != nil && !os.IsNotExist(err) {
		return cfg, nil, err
	}
	_ = cf
	_ = createdCfg
	existingTokens := map[string]string{}
	for _, spec := range []struct {
		name   string
		scopes []string
	}{{"inspect", []string{"inspect"}}, {"layout", []string{"inspect", "layout"}}, {"titles", []string{"inspect", "titles"}}} {
		p := TokenFilePath(dir, spec.name)
		if _, statErr := os.Stat(p); statErr == nil {
			if _, rerr := ReadTokenFile(p); rerr == nil {
				continue
			}
		}
		if _, cerr := CreateToken(dir, spec.name, spec.scopes, true); cerr != nil {
			return cfg, nil, cerr
		}
		t, rerr := ReadTokenFile(p)
		if rerr != nil {
			return cfg, nil, rerr
		}
		existingTokens[spec.name] = t
	}
	return cfg, existingTokens, nil
}

func CheckPerms(dir string) []string {
	var problems []string
	for _, p := range []string{dir, filepath.Join(dir, "credentials")} {
		if info, err := os.Stat(p); err == nil {
			if info.Mode().Perm()&0077 != 0 {
				problems = append(problems, fmt.Sprintf("%s permissions %04o, want 0700", p, info.Mode().Perm()))
			}
		}
	}
	for _, p := range []string{filepath.Join(dir, "config.json"), filepath.Join(dir, "credentials.json")} {
		if info, err := os.Stat(p); err == nil {
			if info.Mode().Perm()&0077 != 0 {
				problems = append(problems, fmt.Sprintf("%s permissions %04o, want 0600", p, info.Mode().Perm()))
			}
		}
	}
	_ = fs.ModePerm
	return problems
}
