package doctor

import (
	"errors"

	"hs2-pilot/internal/assets"
	"hs2-pilot/internal/bridge"
)

func embeddedJS() string { return assets.PilotJS() }

func embeddedBundleID() string {
	m, err := assets.ManifestInfo()
	if err != nil {
		return ""
	}
	return m.BundleID
}

func asCallErr(err error, target **bridge.CallError) bool {
	return errors.As(err, target)
}
