package kdbx

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// testdata の保管庫は testdata/gen.mjs が kdbxweb（nagi-vault の画面と同じライブラリ）で作ったもの
const password = "correct horse battery staple"

var fixtures = []string{
	"argon2id-aes.kdbx",
	"argon2id-chacha20.kdbx",
	"argon2d-aes.kdbx",
	"aeskdf-chacha20.kdbx",
	"nagi-vault-default.kdbx",
}

func load(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ids(t *testing.T) map[string]struct{ ID string } {
	t.Helper()
	var m map[string]struct{ ID string }
	if err := json.Unmarshal(load(t, "ids.json"), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestOpenFixtures(t *testing.T) {
	want := ids(t)
	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			db, err := Open(load(t, name), password)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			entries := db.Entries()
			var titles []string
			for _, e := range entries {
				titles = append(titles, e.Get("Title"))
			}
			// ごみ箱の Old は含まない
			if got, exp := titles, []string{"GitHub", "空のパスワード", "Example API"}; !equal(got, exp) {
				t.Fatalf("titles = %q, want %q", got, exp)
			}

			gh := db.Find(want[name].ID)
			if gh == nil {
				t.Fatalf("GitHub の項目が ID %s で見つからない", want[name].ID)
			}
			// 履歴に old-1・old-2 がある。順番を誤ると、ここが壊れた値になる
			checks := map[string]string{
				"Title": "GitHub", "UserName": "ai-bot", "Password": "gh-secret", "URL": "https://github.com/login",
				"Notes": "メモ\n2 行目", "Token": "ghp_token", "Plain": "not protected",
			}
			for k, v := range checks {
				if got := gh.Get(k); got != v {
					t.Errorf("%s = %q, want %q", k, got, v)
				}
			}
			if !gh.fields["Token"].Protected || gh.fields["Plain"].Protected {
				t.Errorf("保護の印が違う: %+v", gh.fields)
			}
			if got := gh.CustomFieldNames(); !equal(got, []string{"Token", "Plain"}) {
				t.Errorf("CustomFieldNames = %q", got)
			}
			if !equal(gh.Attachments, []string{"key.txt"}) {
				t.Errorf("Attachments = %q", gh.Attachments)
			}
			if gh.GroupPath() != "" {
				t.Errorf("GroupPath = %q", gh.GroupPath())
			}

			api := entries[2]
			if api.Get("Password") != "api-secret" || api.GroupPath() != "開発 / API" {
				t.Errorf("Example API: password=%q group=%q", api.Get("Password"), api.GroupPath())
			}
			if entries[1].Get("Password") != "" {
				t.Errorf("空のパスワード = %q", entries[1].Get("Password"))
			}
		})
	}
}

func TestWrongPassword(t *testing.T) {
	_, err := Open(load(t, "argon2id-aes.kdbx"), "wrong")
	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("err = %v, want ErrWrongPassword", err)
	}
}

func TestBrokenFiles(t *testing.T) {
	good := load(t, "argon2id-chacha20.kdbx")
	cases := map[string][]byte{
		"空":           {},
		"KeePass でない": []byte("hello world, not a kdbx file"),
		"途中で切れた":      good[:len(good)/2],
		"ヘッダーを改変": func() []byte {
			b := append([]byte(nil), good...)
			b[20] ^= 0xFF
			return b
		}(),
		"本文を改変": func() []byte {
			b := append([]byte(nil), good...)
			b[len(b)-40] ^= 0xFF
			return b
		}(),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			db, err := Open(data, password)
			if err == nil || db != nil {
				t.Fatalf("壊れたファイルを開けてしまった")
			}
			if errors.Is(err, ErrWrongPassword) && name != "ヘッダーを改変" {
				t.Errorf("パスワード違いと区別できていない: %v", err)
			}
		})
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
