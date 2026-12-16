package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func f(v float64) *float64 { return &v }

func TestResolve(t *testing.T) {
	c, err := Resolve(File{AppURL: "https://a.example/x", User: "ai@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if c != (Config{AppURL: "https://a.example/x/", User: "ai@example.com", Listen: "127.0.0.1:7660", IdleLockMinutes: 15}) {
		t.Fatalf("%+v", c)
	}
	if !c.IsLoopback() {
		t.Error("127.0.0.1 はループバック")
	}
	c, err = Resolve(File{AppURL: "https://a.example/", User: "u", Listen: "[::]:8000", IdleLockMinutes: f(5)})
	if err != nil || c.Listen != "[::]:8000" || c.IdleLockMinutes != 5 || c.IsLoopback() {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestResolveErrors(t *testing.T) {
	for name, in := range map[string]File{
		"appUrl なし":  {User: "u"},
		"http":       {AppURL: "http://a.example/", User: "u"},
		"user なし":    {AppURL: "https://a.example/"},
		"listen 不正":  {AppURL: "https://a.example/", User: "u", Listen: "nope"},
		"ポート範囲外":     {AppURL: "https://a.example/", User: "u", Listen: "127.0.0.1:70000"},
		"自動ロック 0 分":  {AppURL: "https://a.example/", User: "u", IdleLockMinutes: f(0)},
		"自動ロックが長すぎる": {AppURL: "https://a.example/", User: "u", IdleLockMinutes: f(5000)},
	} {
		if _, err := Resolve(in); err == nil {
			t.Errorf("%s: 通ってしまう", name)
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(dir); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("ファイルが無いときは ErrNotConfigured: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"appUrl":"https://a.example/","user":"ai@example.com","idleLockMinutes":0.5}`), 0o600)
	c, err := Load(dir)
	if err != nil || c.IdleLockMinutes != 0.5 {
		t.Fatalf("%+v %v", c, err)
	}
}
