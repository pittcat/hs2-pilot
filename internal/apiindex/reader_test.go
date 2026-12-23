package apiindex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSearchInspectAmbiguityAndStale(t *testing.T) {
	dir := t.TempDir()
	dts := filepath.Join(dir, "hammerspoon.d.ts")
	content := []byte("declare namespace hs.test { function start(): void {} }")
	if err := os.WriteFile(dts, content, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	idx := Index{Version: 1, DTSPath: dts, DTSSha256: hex.EncodeToString(sum[:]), Symbols: []Symbol{
		{FullName: "hs.a.start", ShortName: "start", Kind: "function", Signatures: []Signature{{ReturnType: "void", SignatureText: "start() => void"}}},
		{FullName: "hs.b.start", ShortName: "start", Kind: "function", Signatures: []Signature{{ReturnType: "void", SignatureText: "start() => void"}}},
	}}
	p := filepath.Join(dir, "idx.json")
	data, _ := json.Marshal(idx)
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	r := &Reader{Path: p}
	res, err := r.Inspect("start")
	if err != nil || res["ambiguous"] != true {
		t.Fatalf("expected ambiguity, got %v %v", res, err)
	}
	res, _ = r.Inspect("hs.b.start")
	if res["found"] != true {
		t.Fatalf("full name inspect failed: %v", res)
	}
	res, _ = r.Inspect("no.such.symbol")
	if res["found"] != false || res["ambiguous"] != false {
		t.Fatalf("missing symbol wrong: %v", res)
	}
	s, _ := r.Search("start", 10)
	if s["stale"] != false {
		t.Fatal("unexpected stale")
	}
	_ = os.WriteFile(dts, append(content, '\n'), 0600)
	s, _ = r.Search("start", 10)
	if s["stale"] != true {
		t.Fatal("expected stale after declaration change")
	}
}
