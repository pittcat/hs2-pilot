package apiindex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"strings"

	"hs2-pilot/internal/protocol"
)

type Param struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Optional bool   `json:"optional"`
	Doc      string `json:"doc"`
}

type Signature struct {
	Params        []Param `json:"params"`
	ReturnType    string  `json:"returnType"`
	Doc           string  `json:"doc"`
	SignatureText string  `json:"signatureText"`
}

type Symbol struct {
	FullName      string      `json:"fullName"`
	ShortName     string      `json:"shortName"`
	Namespace     string      `json:"namespace"`
	Kind          string      `json:"kind"`
	Doc           string      `json:"doc"`
	Line          int         `json:"line"`
	File          string      `json:"file"`
	Signatures    []Signature `json:"signatures"`
	OverloadCount int         `json:"overloadCount"`
}

type Index struct {
	Version     int      `json:"version"`
	DTSPath     string   `json:"dtsPath"`
	DTSSha256   string   `json:"dtsSha256"`
	DTSBytes    int64    `json:"dtsBytes"`
	GeneratedAt string   `json:"generatedAt"`
	SymbolCount int      `json:"symbolCount"`
	Symbols     []Symbol `json:"symbols"`
}

type Reader struct {
	Path string
}

func (r *Reader) load() (*Index, error) {
	data, err := os.ReadFile(r.Path)
	if err != nil {
		return nil, protocol.E("API_INDEX_MISSING", "API index not found; run hs2-pilot api index", "hs2-pilot api index")
	}
	var idx Index
	if err := json.Unmarshal(data, &idx); err != nil || idx.Version != 1 {
		return nil, protocol.E("API_INDEX_CORRUPT", "API index is invalid or unsupported version", "run hs2-pilot api index to regenerate")
	}
	return &idx, nil
}

func staleStatus(idx *Index) (bool, string) {
	data, err := os.ReadFile(idx.DTSPath)
	if err != nil {
		return true, "declaration file moved or unreadable; regenerate with hs2-pilot api index"
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != idx.DTSSha256 {
		return true, "hammerspoon.d.ts digest changed since index was generated; run hs2-pilot api index"
	}
	return false, ""
}

func (r *Reader) Search(query string, limit int) (map[string]any, error) {
	idx, err := r.load()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	q := strings.ToLower(strings.TrimSpace(query))
	type scored struct {
		s Symbol
		score int
	}
	var matches []scored
	for _, s := range idx.Symbols {
		full := strings.ToLower(s.FullName)
		short := strings.ToLower(s.ShortName)
		score := 0
		switch {
		case full == q:
			score = 1000
		case short == q:
			score = 800
		case strings.HasPrefix(full, q):
			score = 600
		case strings.HasPrefix(short, q):
			score = 400
		case strings.Contains(full, q):
			score = 200
		case strings.Contains(strings.ToLower(s.Doc), q):
			score = 20
		}
		if score > 0 {
			matches = append(matches, scored{s: s, score: score})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].s.FullName < matches[j].s.FullName
	})
	total := len(matches)
	if total > limit {
		matches = matches[:limit]
	}
	results := make([]map[string]any, 0, len(matches))
	shortCounts := map[string]int{}
	for _, m := range matches {
		shortCounts[m.s.ShortName]++
	}
	for _, m := range matches {
		sigText := ""
		ret := ""
		if len(m.s.Signatures) > 0 {
			sigText = m.s.Signatures[0].SignatureText
			ret = m.s.Signatures[0].ReturnType
		}
		doc := m.s.Doc
		runes := []rune(doc)
		if len(runes) > 240 {
			doc = string(runes[:240])
		}
		results = append(results, map[string]any{
			"fullName": m.s.FullName, "shortName": m.s.ShortName, "kind": m.s.Kind,
			"returnType": ret, "signature": sigText, "line": m.s.Line, "doc": doc,
		})
	}
	stale, hint := staleStatus(idx)
	return map[string]any{
		"query": query, "total": total, "count": len(results), "results": results,
		"dtsSha256": idx.DTSSha256, "stale": stale, "staleHint": hint,
	}, nil
}

func (r *Reader) Inspect(name string) (map[string]any, error) {
	idx, err := r.load()
	if err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	for _, s := range idx.Symbols {
		if s.FullName == name {
			stale, hint := staleStatus(idx)
			return map[string]any{"found": true, "ambiguous": false, "symbol": s, "stale": stale, "staleHint": hint}, nil
		}
	}
	var candidates []string
	lower := strings.ToLower(name)
	for _, s := range idx.Symbols {
		if strings.ToLower(s.ShortName) == lower || strings.ToLower(s.FullName) == lower {
			candidates = append(candidates, s.FullName)
		}
	}
	if len(candidates) == 1 {
		return r.Inspect(candidates[0])
	}
	stale, hint := staleStatus(idx)
	if len(candidates) > 1 {
		return map[string]any{"found": false, "ambiguous": true, "symbol": name, "candidates": candidates, "message": "short name is ambiguous; call hs2_api_inspect with a full name", "stale": stale, "staleHint": hint}, nil
	}
	return map[string]any{"found": false, "ambiguous": false, "symbol": name, "candidates": []string{}, "message": "symbol not found in local hammerspoon.d.ts index", "stale": stale, "staleHint": hint}, nil
}
