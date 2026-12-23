package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFakeBin(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'hs2 2.0.0-test'; exit 0; fi\necho '{}'\n"
	if err := os.WriteFile(p, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestT01OnlyHS2Selected(t *testing.T) {
	dir := t.TempDir()
	bin1 := filepath.Join(dir, "both")
	hsPath := writeFakeBin(t, bin1, "hs")
	hs2Path := writeFakeBin(t, bin1, "hs2")
	t.Setenv("PATH", bin1)
	got, err := DiscoverHS2("")
	wantResolved, _ := filepath.EvalSymlinks(hs2Path)
	if err != nil || got != wantResolved {
		t.Fatalf("expected hs2 selected, got %s %v", got, err)
	}
	if _, err := DiscoverHS2(hsPath); err == nil {
		t.Fatal("explicit legacy hs accepted")
	}
	binOnlyHS := filepath.Join(dir, "only-hs")
	writeFakeBin(t, binOnlyHS, "hs")
	t.Setenv("PATH", binOnlyHS)
	if _, err := DiscoverHS2(""); err == nil {
		t.Fatal("legacy hs in PATH accepted as hs2")
	}
}

func TestTokenPermissionsAndHashLookup(t *testing.T) {
	dir := t.TempDir()
	tok, err := CreateToken(dir, "testtok", []string{"inspect"}, false)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(TokenFilePath(dir, "testtok"))
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatalf("bad token mode: %v %v", fi, err)
	}
	p, ok := ResolvePrincipal(dir, tok)
	if !ok || p.Name != "testtok" || !p.Has("inspect") || p.Has("layout") {
		t.Fatalf("principal mismatch: %+v %v", p, ok)
	}
	if _, ok := ResolvePrincipal(dir, "wrong"); ok {
		t.Fatal("wrong token resolved")
	}
	if err := os.Chmod(TokenFilePath(dir, "testtok"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTokenFile(TokenFilePath(dir, "testtok")); err == nil {
		t.Fatal("0644 token file accepted")
	}
}
