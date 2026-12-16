package tokens

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestAddVerifyRemove(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sub", "tokens.json")
	s, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := s.Add("cli")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^nbt_[A-Za-z0-9_-]{43}$`).MatchString(cli) {
		t.Fatalf("形式が違う: %s", cli)
	}
	b, _ := os.ReadFile(file)
	if strings.Contains(string(b), cli) {
		t.Fatal("ファイルにトークンそのものが残っている")
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o600 {
			t.Errorf("ファイルの権限 = %v", fi.Mode().Perm())
		}
		if fi, _ := os.Stat(filepath.Dir(file)); fi.Mode().Perm() != 0o700 {
			t.Errorf("ディレクトリの権限 = %v", fi.Mode().Perm())
		}
	}

	ext, _ := s.Add("extension")
	r, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	for tok, want := range map[string]string{cli: "cli", ext: "extension", cli + "x": "", "nbt_wrong": "", "": ""} {
		if got := r.Verify(tok); got != want {
			t.Errorf("Verify(%q) = %q, want %q", tok, got, want)
		}
	}
	if _, err := r.Add("cli"); err == nil {
		t.Error("同じ名前を作れてしまう")
	}
	if _, err := r.Add("Bad Name"); err == nil {
		t.Error("不正な名前を作れてしまう")
	}
	if ok, _ := r.Remove("cli"); !ok {
		t.Error("消せない")
	}
	if ok, _ := r.Remove("cli"); ok {
		t.Error("2 回消せてしまう")
	}
	if r.Verify(cli) != "" || r.Verify(ext) != "extension" {
		t.Error("消した後の照合が違う")
	}
}

// TypeScript 版で作ったファイル（同じ形式）を読める
func TestCompatibleFormat(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tokens.json")
	// トークン "nbt_abc" の SHA-256
	os.WriteFile(file, []byte(`{"tokens":[{"name":"cli","hash":"1bb01b87ed09628bff20a268fc41681d5ba2b0998ec599356ccb0aa3cd3074e0","createdAt":"2026-12-16T00:00:00Z"},{"name":"bad","hash":"zz"}]}`), 0o600)
	s, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(s.List()); n != 1 {
		t.Fatalf("不正なハッシュの行を除いて 1 件のはず: %d", n)
	}
	if s.Verify("nbt_abc") != "cli" {
		t.Error("TypeScript 版と同じハッシュで照合できない")
	}
}
