package vault

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/perorin0418/nagi-vault/bastion/internal/kdbx"
)

func open(t *testing.T) *kdbx.Database {
	b, err := os.ReadFile(filepath.Join("..", "kdbx", "testdata", "argon2id-chacha20.kdbx"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := kdbx.Open(b, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestFilter(t *testing.T) {
	s := New(15, nil)
	s.Unlock(open(t))
	defer s.Lock("test")
	titles := func(f Filter) []string {
		l, err := s.List(f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range l {
			out = append(out, e.Title)
		}
		return out
	}
	cases := []struct {
		f    Filter
		want []string
	}{
		{Filter{Q: "GIT"}, []string{"GitHub"}},
		{Filter{Q: "開発"}, []string{"Example API"}},
		{Filter{URL: "https://github.com/settings"}, []string{"GitHub"}},
		{Filter{URL: "https://evil-github.com/"}, nil},
		{Filter{}, []string{"GitHub", "空のパスワード", "Example API"}},
	}
	for _, c := range cases {
		if got := titles(c.f); len(got) != len(c.want) || (len(got) > 0 && got[0] != c.want[0]) {
			t.Errorf("%+v: %q, want %q", c.f, got, c.want)
		}
	}
}

func TestURLMatches(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"https://github.com", "https://github.com/x", true},
		{"github.com", "https://gist.github.com/", true},
		{"https://github.com", "https://github.com.evil.com/", false},
		{"https://api.example.com", "https://example.com", false},
		{"", "https://example.com", false},
	} {
		if got := URLMatches(c.a, c.b); got != c.want {
			t.Errorf("%s %s: %v", c.a, c.b, got)
		}
	}
}

func TestIdleLock(t *testing.T) {
	locked := make(chan string, 2)
	s := New(1.0/600, func(r string) { locked <- r }) // 0.1 秒
	s.Unlock(open(t))
	time.Sleep(60 * time.Millisecond)
	s.Touch()
	time.Sleep(60 * time.Millisecond)
	if s.Locked() {
		t.Fatal("使われたのに施錠された")
	}
	select {
	case r := <-locked:
		if r != "idle" {
			t.Fatal(r)
		}
	case <-time.After(time.Second):
		t.Fatal("施錠されない")
	}
	if !s.Locked() {
		t.Fatal("施錠の状態になっていない")
	}
	if _, err := s.List(Filter{}); err != ErrLocked {
		t.Fatal(err)
	}
	// 解錠し直しても、古いタイマーで施錠されない
	s.Unlock(open(t))
	if s.Locked() {
		t.Fatal("解錠できない")
	}
	s.Lock("manual")
	if r := <-locked; r != "manual" {
		t.Fatal(r)
	}
}
