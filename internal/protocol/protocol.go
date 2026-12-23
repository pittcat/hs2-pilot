package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
)

const Version = 1
const MaxRequestBytes = 64 * 1024

var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)
var ptyDeviceRe = regexp.MustCompile(`^/dev/(ttys[0-9]{3,4}|pts/[0-9]{1,6})$`)

func validPreviewURI(uri string) bool {
	if !strings.HasPrefix(uri, "file://") || len(uri) > 4096 {
		return false
	}
	for _, r := range uri {
		if r == '#' || r == '?' || (r < 0x20) || r == 0x7f {
			return false
		}
	}
	return true
}

var opFields = map[string][]string{
	"probe":               {"value", "echo"},
	"health":              {},
	"window.list":         {"pid", "includeTitle"},
	"window.focused":      {"includeTitle"},
	"screen.list":         {},
	"windows.inspect":     {"ids"},
	"window.focus":        {"id", "pid"},
	"windows.applyFrames": {"moves", "skipMatching", "tolerance", "focusId"},
	"geometry.splitRects": {"x", "y", "w", "h", "ratio"},
	"preview.bridge":      {"action", "uri", "source"},
	"config.reload":       {},
	"dev.status":          {},
	"dev.scenario":        {"action", "params"},
	"notify.enqueue":      {"item", "url", "token"},
}

type Request struct {
	ProtocolVersion int            `json:"protocolVersion"`
	RequestID       string         `json:"requestId"`
	Op              string         `json:"op"`
	Args            map[string]any `json:"args"`
	BundleID        string         `json:"bundleId,omitempty"`
}

type ErrorBody struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Recovery string `json:"recovery,omitempty"`
}

type Response struct {
	ProtocolVersion int            `json:"protocolVersion"`
	RequestID       string         `json:"requestId"`
	BundleID        string         `json:"bundleId"`
	OK              bool           `json:"ok"`
	Data            map[string]any `json:"data,omitempty"`
	Error           *ErrorBody     `json:"error,omitempty"`
}

type CodedError struct {
	Code     string
	Message  string
	Recovery string
	Data     map[string]any
}

func (e *CodedError) Error() string { return e.Message }

func E(code, msg, recovery string) *CodedError {
	return &CodedError{Code: code, Message: msg, Recovery: recovery}
}

func ValidateRequest(req *Request) error {
	if req.ProtocolVersion != Version {
		return E("VERSION_MISMATCH", "unsupported protocolVersion", "")
	}
	if !requestIDRe.MatchString(req.RequestID) {
		return E("INVALID_REQUEST", "invalid requestId", "")
	}
	allowed, ok := opFields[req.Op]
	if !ok {
		return E("UNKNOWN_OP", "unsupported operation", "")
	}
	if req.Args == nil {
		return E("INVALID_REQUEST", "args must be an object", "")
	}
	allowedSet := map[string]bool{}
	for _, k := range allowed {
		allowedSet[k] = true
	}
	for k := range req.Args {
		if !allowedSet[k] {
			return E("INVALID_ARGUMENT", "unknown field: "+k, "")
		}
	}
	return validateArgs(req.Op, req.Args)
}

func DecodeRequest(data []byte) (*Request, error) {
	if len(data) > MaxRequestBytes {
		return nil, E("INVALID_REQUEST", "request exceeds size limit", "")
	}
	var req Request
	if err := DecodeStrict(data, &req); err != nil {
		return nil, E("INVALID_REQUEST", "invalid request JSON: "+err.Error(), "")
	}
	if err := ValidateRequest(&req); err != nil {
		return nil, err
	}
	return &req, nil
}

func DecodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("unexpected trailing JSON value")
		}
		return err
	}
	return nil
}

func finiteNumber(v any, name string) (float64, error) {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	case int32:
		f = float64(n)
	case json.Number:
		parsed, err := n.Float64()
		if err != nil {
			return 0, E("INVALID_ARGUMENT", name+" must be a finite number", "")
		}
		f = parsed
	default:
		return 0, E("INVALID_ARGUMENT", name+" must be a finite number", "")
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, E("INVALID_ARGUMENT", name+" must be a finite number", "")
	}
	return f, nil
}

func intNumber(v any, name string, min, max float64) (int, error) {
	f, err := finiteNumber(v, name)
	if err != nil {
		return 0, err
	}
	if f != math.Trunc(f) || f < min || f > max {
		return 0, E("INVALID_ARGUMENT", fmt.Sprintf("%s out of range", name), "")
	}
	return int(f), nil
}

func boolValue(v any, name string) error {
	if _, ok := v.(bool); !ok {
		return E("INVALID_ARGUMENT", name+" must be boolean", "")
	}
	return nil
}

func validRectValue(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if len(m) != 4 {
		return false
	}
	for _, k := range []string{"x", "y", "w", "h"} {
		f, err := finiteNumber(m[k], k)
		if err != nil {
			return false
		}
		if (k == "w" || k == "h") && (f <= 0 || f > 100000) {
			return false
		}
	}
	return true
}

func validateArgs(op string, a map[string]any) error {
	switch op {
	case "probe":
		if v, ok := a["value"]; ok {
			if _, err := finiteNumber(v, "value"); err != nil {
				return err
			}
		}
		if v, ok := a["echo"]; ok {
			s, ok := v.(string)
			if !ok || len(s) > 4096*4 {
				return E("INVALID_ARGUMENT", "echo must be a string", "")
			}
		}
	case "window.list":
		if v, ok := a["pid"]; ok {
			if _, err := intNumber(v, "pid", 1, 10000000); err != nil {
				return err
			}
		}
		if v, ok := a["includeTitle"]; ok {
			if err := boolValue(v, "includeTitle"); err != nil {
				return err
			}
		}
	case "windows.inspect":
		ids, ok := a["ids"].([]any)
		if !ok || len(ids) < 1 || len(ids) > 16 {
			return E("INVALID_ARGUMENT", "ids must contain 1..16 items", "")
		}
		for _, v := range ids {
			if _, err := intNumber(v, "id", 1, 2147483647); err != nil {
				return err
			}
		}
	case "window.focus":
		if _, err := intNumber(a["id"], "id", 1, 2147483647); err != nil {
			return err
		}
		if v, ok := a["pid"]; ok {
			if _, err := intNumber(v, "pid", 1, 10000000); err != nil {
				return err
			}
		}
	case "geometry.splitRects":
		if !validRectValue(map[string]any{"x": a["x"], "y": a["y"], "w": a["w"], "h": a["h"]}) {
			return E("INVALID_ARGUMENT", "invalid frame", "")
		}
		r, err := finiteNumber(a["ratio"], "ratio")
		if err != nil || r < 0.3 || r > 0.7 {
			return E("INVALID_ARGUMENT", "ratio must be in [0.3,0.7]", "")
		}
	case "windows.applyFrames":
		moves, ok := a["moves"].([]any)
		if !ok || len(moves) < 1 || len(moves) > 4 {
			return E("INVALID_ARGUMENT", "moves must contain 1..4 items", "")
		}
		for _, mv := range moves {
			m, ok := mv.(map[string]any)
			if !ok {
				return E("INVALID_ARGUMENT", "move must be object", "")
			}
			for k := range m {
				switch k {
				case "id", "pid", "target", "expected", "screenUuid":
				default:
					return E("INVALID_ARGUMENT", "unknown move field: "+k, "")
				}
			}
			if _, err := intNumber(m["id"], "id", 1, 2147483647); err != nil {
				return err
			}
			if pv, ok := m["pid"]; ok {
				if _, err := intNumber(pv, "pid", 1, 10000000); err != nil {
					return err
				}
			}
			if !validRectValue(m["target"]) {
				return E("INVALID_ARGUMENT", "invalid target rect", "")
			}
			if ev, ok := m["expected"]; ok && ev != nil && !validRectValue(ev) {
				return E("INVALID_ARGUMENT", "invalid expected rect", "")
			}
		}
	case "preview.bridge":
		act, _ := a["action"].(string)
		if act != "status" && act != "open" && act != "exit" {
			return E("INVALID_ARGUMENT", "invalid preview action", "")
		}
		if act == "open" {
			uri, ok := a["uri"].(string)
			if !ok || !validPreviewURI(uri) {
				return E("INVALID_ARGUMENT", "preview uri must be a plain local file:// URI", "")
			}
			src, ok := a["source"].(map[string]any)
			if !ok || len(src) != 1 {
				return E("INVALID_ARGUMENT", "preview source must contain only tty", "")
			}
			tty, ok := src["tty"].(string)
			if !ok || !ptyDeviceRe.MatchString(tty) {
				return E("INVALID_ARGUMENT", "preview source tty must be a local PTY device name", "")
			}
		} else {
			if _, ok := a["uri"]; ok {
				return E("INVALID_ARGUMENT", "uri is only allowed for preview open", "")
			}
			if _, ok := a["source"]; ok {
				return E("INVALID_ARGUMENT", "source is only allowed for preview open", "")
			}
		}
	case "dev.scenario":
		act, _ := a["action"].(string)
		switch act {
		case "discover", "preflight", "arrange", "act", "restore":
		default:
			return E("INVALID_ARGUMENT", "invalid dev.scenario action", "")
		}
		pv, hasP := a["params"]
		if act == "act" && !hasP {
			return E("INVALID_ARGUMENT", "params required for dev.scenario act", "")
		}
		if hasP {
			pm, ok := pv.(map[string]any)
			if !ok || len(pm) > 8 {
				return E("INVALID_ARGUMENT", "dev.scenario params must be a small object", "")
			}
			for k, v := range pm {
				switch k {
				case "scenario", "runToken":
					s, ok := v.(string)
					if !ok || len(s) == 0 || len(s) > 80 {
						return E("INVALID_ARGUMENT", "dev.scenario "+k+" must be 1..80 char string", "")
					}
				case "subAction":
					s, ok := v.(string)
					if !ok {
						return E("INVALID_ARGUMENT", "subAction must be string", "")
					}
					switch s {
					case "hotkey-direct", "hotkey-physical", "close-test-window", "noop":
					default:
						return E("INVALID_ARGUMENT", "unsupported dev.scenario subAction", "")
					}
				case "windowId":
					if _, err := intNumber(v, "windowId", 1, 2147483647); err != nil {
						return err
					}
				default:
					return E("INVALID_ARGUMENT", "unknown dev.scenario params field: "+k, "")
				}
			}
			sub, _ := pm["subAction"].(string)
			if act == "act" && sub == "" {
				return E("INVALID_ARGUMENT", "subAction is required for dev.scenario act", "")
			}
			if sub == "close-test-window" {
				if _, ok := pm["windowId"]; !ok {
					return E("INVALID_ARGUMENT", "windowId is required for close-test-window", "")
				}
			}
		}
	case "notify.enqueue":
		if _, ok := a["item"].(map[string]any); !ok {
			return E("INVALID_ARGUMENT", "item must be object", "")
		}
	}
	return nil
}
