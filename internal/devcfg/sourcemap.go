package devcfg

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var b64VLQ = func() map[byte]int {
	m := make(map[byte]int, 64)
	const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	for i := 0; i < len(chars); i++ {
		m[chars[i]] = i
	}
	return m
}()

type smSeg struct {
	genCol   int
	srcIdx   int
	origLine int
	origCol  int
}

// SourceMap decodes VLQ mappings for generated JS positions into original TS sources.
type SourceMap struct {
	Sources []string
	lines   map[int][]smSeg
}

func decodeVLQ(seg string) ([]int, error) {
	var out []int
	value, shift := 0, 0
	for i := 0; i < len(seg); i++ {
		d, ok := b64VLQ[seg[i]]
		if !ok {
			return nil, errors.New("invalid base64 VLQ character")
		}
		value |= (d & 31) << shift
		if d&32 != 0 {
			shift += 5
			if shift > 60 {
				return nil, errors.New("VLQ value overflow")
			}
		} else {
			neg := value & 1
			v := value >> 1
			if neg == 1 {
				v = -v
			}
			out = append(out, v)
			value, shift = 0, 0
		}
	}
	if shift != 0 {
		return nil, errors.New("truncated VLQ segment")
	}
	return out, nil
}

func ParseSourceMap(data []byte) (*SourceMap, error) {
	var raw struct {
		Mappings string   `json:"mappings"`
		Sources  []string `json:"sources"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw.Mappings == "" {
		return nil, errors.New("source map has empty mappings")
	}
	sm := &SourceMap{Sources: raw.Sources, lines: map[int][]smSeg{}}
	srcIdx, origLine, origCol := 0, 0, 0
	lines := strings.Split(raw.Mappings, ";")
	for genLine, lineStr := range lines {
		if lineStr == "" {
			continue
		}
		genCol := 0
		for _, segStr := range strings.Split(lineStr, ",") {
			fields, err := decodeVLQ(segStr)
			if err != nil {
				continue
			}
			if len(fields) == 0 {
				continue
			}
			genCol += fields[0]
			if len(fields) >= 4 {
				srcIdx += fields[1]
				origLine += fields[2]
				origCol += fields[3]
				if srcIdx >= 0 && srcIdx < len(sm.Sources) && origLine >= 0 {
					sm.lines[genLine] = append(sm.lines[genLine], smSeg{genCol: genCol, srcIdx: srcIdx, origLine: origLine, origCol: origCol})
				}
			}
		}
	}
	return sm, nil
}

func (sm *SourceMap) Lookup(genLine, genCol int) (string, int, int, bool) {
	if sm == nil || genLine < 1 || genCol < 1 {
		return "", 0, 0, false
	}
	segs := sm.lines[genLine-1]
	if len(segs) == 0 {
		return "", 0, 0, false
	}
	target := genCol - 1
	idx := sort.Search(len(segs), func(i int) bool { return segs[i].genCol > target }) - 1
	if idx < 0 {
		return "", 0, 0, false
	}
	s := segs[idx]
	return sm.Sources[s.srcIdx], s.origLine + 1, s.origCol + 1, true
}

var stackFrameRe = regexp.MustCompile(`^(?:(.*)@)?(?:file://)?(.+):(\d+):(\d+)$`)

// MapStack maps generated bundle.js stack frames to original project TS positions.
// Returns mapped frames, original frames and whether at least one frame mapped.
func MapStack(sm *SourceMap, rawStack []string, bundlePath string) ([]string, []string, bool) {
	rawCopy := append([]string{}, rawStack...)
	if sm == nil {
		return rawCopy, rawCopy, false
	}
	base := filepath.Base(bundlePath)
	mapped := make([]string, 0, len(rawStack))
	anyMapped := false
	for _, frame := range rawStack {
		m := stackFrameRe.FindStringSubmatch(strings.TrimSpace(frame))
		if m == nil || filepath.Base(m[2]) != base {
			mapped = append(mapped, frame)
			continue
		}
		line, _ := strconv.Atoi(m[3])
		col, _ := strconv.Atoi(m[4])
		// HS2 CommonJS loader prepends one wrapper line (measured on real HS2: file line N -> stack line N+1, column unchanged).
		src, oLine, oCol, ok := sm.Lookup(line-1, col)
		if !ok {
			src, oLine, oCol, ok = sm.Lookup(line, col)
		}
		if !ok {
			mapped = append(mapped, frame)
			continue
		}
		anyMapped = true
		srcName := filepath.ToSlash(src)
		name := m[1]
		if name != "" {
			mapped = append(mapped, name+" ("+srcName+":"+strconv.Itoa(oLine)+":"+strconv.Itoa(oCol)+")")
		} else {
			mapped = append(mapped, srcName+":"+strconv.Itoa(oLine)+":"+strconv.Itoa(oCol))
		}
	}
	return mapped, rawCopy, anyMapped
}

func readSourceMap(path string) (*SourceMap, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseSourceMap(b)
}
