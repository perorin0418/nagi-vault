package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/perorin0418/nagi-vault/bastion/internal/audit"
	"github.com/perorin0418/nagi-vault/bastion/internal/kdbx"
	"github.com/perorin0418/nagi-vault/bastion/internal/vault"
)

const token = "nbt_valid"

type fakeTokens struct{}

func (fakeTokens) Verify(t string) string {
	if t == token {
		return "cli"
	}
	return ""
}

type env struct {
	srv   *httptest.Server
	state *vault.State
	audit []audit.Record
	locks []string
}

func setup(t *testing.T) *env {
	t.Helper()
	e := &env{}
	e.state = vault.New(15, func(r string) { e.locks = append(e.locks, r) })
	e.srv = httptest.NewServer(Handler(Deps{Tokens: fakeTokens{}, Vault: e.state, Audit: func(r audit.Record) { e.audit = append(e.audit, r) }, LockedMessage: "unlock please"}))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) unlock(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "kdbx", "testdata", "argon2id-aes.kdbx"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := kdbx.Open(b, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	e.state.Unlock(db)
}

func (e *env) do(t *testing.T, method, path, tok string, body io.Reader) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	if tok != "" {
		req.Header.Set("Authorization", tok)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(res.Body).Decode(&m)
	return res, m
}

func TestAuth(t *testing.T) {
	e := setup(t)
	for _, h := range []string{"", "Bearer nbt_wrong", "Basic x", "Bearer  " + token} {
		res, _ := e.do(t, "GET", "/v1/status", h, nil)
		if res.StatusCode != 401 {
			t.Errorf("%q: %d", h, res.StatusCode)
		}
	}
	last := e.audit[len(e.audit)-1]
	if last["status"] != 401 || last["client"] != nil {
		t.Errorf("記録: %v", last)
	}
	res, _ := e.do(t, "POST", "/v1/lock", "Bearer "+token, strings.NewReader("x"))
	if res.StatusCode != 413 {
		t.Errorf("本文付き: %d", res.StatusCode)
	}
}

func TestLocked(t *testing.T) {
	e := setup(t)
	_, st := e.do(t, "GET", "/v1/status", "Bearer "+token, nil)
	if st["locked"] != true || st["entries"] != nil {
		t.Errorf("status: %v", st)
	}
	for _, p := range []string{"/v1/entries", "/v1/entries/abc"} {
		res, m := e.do(t, "GET", p, "Bearer "+token, nil)
		if res.StatusCode != 423 || m["message"] != "unlock please" {
			t.Errorf("%s: %d %v", p, res.StatusCode, m)
		}
	}
}

func TestUnlocked(t *testing.T) {
	e := setup(t)
	e.unlock(t)
	res, m := e.do(t, "GET", "/v1/entries?q=git", "Bearer "+token, nil)
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	list := m["entries"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["title"] != "GitHub" {
		t.Fatalf("%v", list)
	}
	raw, _ := json.Marshal(m)
	if strings.Contains(string(raw), "gh-secret") {
		t.Fatal("一覧に値が入っている")
	}
	id := list[0].(map[string]any)["id"].(string)
	res, m = e.do(t, "GET", "/v1/entries/"+id, "Bearer "+token, nil)
	if res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal(res.StatusCode)
	}
	entry := m["entry"].(map[string]any)
	if entry["password"] != "gh-secret" || entry["fields"].(map[string]any)["Token"] != "ghp_token" || entry["notes"] != "メモ\n2 行目" {
		t.Errorf("%v", entry)
	}
	last := e.audit[len(e.audit)-1]
	if last["title"] != "GitHub" || last["client"] != "cli" || last["status"] != 200 {
		t.Errorf("記録: %v", last)
	}
	all, _ := json.Marshal(e.audit)
	for _, s := range []string{"gh-secret", "ghp_token", "api-secret", "old-"} {
		if strings.Contains(string(all), s) {
			t.Errorf("記録に値 %q が入っている", s)
		}
	}

	for p, want := range map[string]int{"/v1/entries/AAAAAAAAAAAAAAAAAAAAAA": 404, "/v1/entries/a.b": 400, "/nope": 404, "/v1/entries/a/b": 404} {
		if res, _ := e.do(t, "GET", p, "Bearer "+token, nil); res.StatusCode != want {
			t.Errorf("%s: %d, want %d", p, res.StatusCode, want)
		}
	}
	if res, _ := e.do(t, "DELETE", "/v1/entries", "Bearer "+token, nil); res.StatusCode != 405 {
		t.Errorf("DELETE: %d", res.StatusCode)
	}

	if res, _ := e.do(t, "POST", "/v1/lock", "Bearer "+token, nil); res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	if !e.state.Locked() || len(e.locks) != 1 || e.locks[0] != "request:cli" {
		t.Errorf("施錠されていない: %v", e.locks)
	}
}
