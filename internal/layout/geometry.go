package layout

import (
	"fmt"
	"math"

	"hs2-pilot/internal/protocol"
)

const Tolerance = 2.0

type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

func ValidateRatio(r float64) error {
	if math.IsNaN(r) || math.IsInf(r, 0) || r < 0.3 || r > 0.7 {
		return protocol.E("INVALID_ARGUMENT", "ratio must be finite and in [0.3,0.7]", "")
	}
	return nil
}

func ComputeSplit(area Rect, ratio float64) (Rect, Rect, error) {
	if err := ValidateRatio(ratio); err != nil {
		return Rect{}, Rect{}, err
	}
	for _, f := range []float64{area.X, area.Y, area.W, area.H} {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return Rect{}, Rect{}, protocol.E("INVALID_ARGUMENT", "area must be finite", "")
		}
	}
	if area.W <= 0 || area.H <= 0 || area.W > 100000 || area.H > 100000 {
		return Rect{}, Rect{}, protocol.E("INVALID_ARGUMENT", "area dimensions out of range", "")
	}
	leftW := math.Round(area.W * ratio)
	if leftW <= 0 || area.W-leftW <= 0 {
		return Rect{}, Rect{}, protocol.E("INVALID_ARGUMENT", "computed pane width is zero", "")
	}
	left := Rect{X: area.X, Y: area.Y, W: leftW, H: area.H}
	right := Rect{X: area.X + leftW, Y: area.Y, W: area.W - leftW, H: area.H}
	return left, right, nil
}

func Close(a, b Rect, tol float64) bool {
	if tol < 0 || math.IsNaN(tol) || math.IsInf(tol, 0) {
		return false
	}
	return math.Abs(a.X-b.X) <= tol && math.Abs(a.Y-b.Y) <= tol && math.Abs(a.W-b.W) <= tol && math.Abs(a.H-b.H) <= tol
}

func rectFromMap(m map[string]any) (Rect, error) {
	if m == nil {
		return Rect{}, fmt.Errorf("missing rect")
	}
	out := Rect{}
	var ok bool
	if out.X, ok = m["x"].(float64); !ok {
		return Rect{}, fmt.Errorf("rect.x missing")
	}
	if out.Y, ok = m["y"].(float64); !ok {
		return Rect{}, fmt.Errorf("rect.y missing")
	}
	if out.W, ok = m["w"].(float64); !ok {
		return Rect{}, fmt.Errorf("rect.w missing")
	}
	if out.H, ok = m["h"].(float64); !ok {
		return Rect{}, fmt.Errorf("rect.h missing")
	}
	return out, nil
}
