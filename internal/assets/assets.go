package assets

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed pilot.js
var pilotJS string

//go:embed manifest.json
var manifestJSON []byte

//go:embed SKILL.md
var skillMD string

//go:embed notify-module.js
var notifyModuleJS string

//go:embed templates.json
var templatesJSON []byte

type Manifest struct {
	ProtocolVersion int      `json:"protocolVersion"`
	BundleID        string   `json:"bundleId"`
	SourceDigest    string   `json:"sourceDigest"`
	DTSSha256       string   `json:"dtsSha256"`
	DTSVersion      string   `json:"dtsVersion"`
	BuiltWith       string   `json:"builtWith"`
	Files           []string `json:"files"`
}

func PilotJS() string        { return pilotJS }
func NotifyModuleJS() string { return notifyModuleJS }
func Skill() string          { return skillMD }
func TemplatesJSON() []byte  { return append([]byte(nil), templatesJSON...) }

func ManifestInfo() (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(manifestJSON, &m); err != nil {
		return Manifest{}, fmt.Errorf("decode embedded manifest: %w", err)
	}
	if m.BundleID == "" || m.ProtocolVersion != 1 {
		return Manifest{}, fmt.Errorf("invalid embedded manifest")
	}
	return m, nil
}
