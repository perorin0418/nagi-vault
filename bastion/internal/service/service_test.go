package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/perorin0418/nagi-vault/bastion/internal/audit"
	"github.com/perorin0418/nagi-vault/bastion/internal/cognito"
	"github.com/perorin0418/nagi-vault/bastion/internal/config"
	"github.com/perorin0418/nagi-vault/bastion/internal/kdbx"
)

const password = "correct horse battery staple"

// fakeAWS は nagi-vault の画面（config.json）・API・S3・Cognito のトークン発行口をまとめて真似る。
type fakeAWS struct {
	mu        sync.Mutex
	email     string
	vault     []byte
	refreshOK bool
	apiAuth   []string
	s3Auth    []string
	expiresIn int
}

func jwt(claims map[string]string) string {
	b, _ := json.Marshal(claims)
	return "h." + base64.RawURLEncoding.EncodeToString(b) + ".s"
}

func (f *fakeAWS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Host == "app.test" && r.URL.Path == "/config.json":
		json.NewEncoder(w).Encode(map[string]string{"region": "us-east-1", "userPoolId": "p", "cognitoDomain": "auth.test", "bastionClientId": "bastion1"})
	case r.Host == "app.test" && r.URL.Path == "/api/vault":
		f.apiAuth = append(f.apiAuth, r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer access-ok" {
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"downloadUrl": "https://s3.test/v?sig=secret", "maxBytes": 1 << 20})
	case r.Host == "s3.test":
		f.s3Auth = append(f.s3Auth, r.Header.Get("Authorization"))
		w.Header().Set("ETag", `"e1"`)
		w.Write(f.vault)
	case r.Host == "auth.test" && r.URL.Path == "/oauth2/token":
		r.ParseForm()
		if r.Form.Get("client_id") != "bastion1" {
			w.WriteHeader(400)
			return
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if r.Form.Get("code") != "good-code" || r.Form.Get("redirect_uri") != cognito.CallbackURL || r.Form.Get("code_verifier") == "" {
				w.WriteHeader(400)
				return
			}
		case "refresh_token":
			if !f.refreshOK {
				w.WriteHeader(400)
				return
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"access_token": "access-ok", "id_token": jwt(map[string]string{"email": f.email}), "refresh_token": "refresh-1", "expires_in": f.expiresIn})
	default:
		w.WriteHeader(404)
	}
}

// rewrite はどのホスト宛ての要求も、テスト用の TLS サーバーへ送る（Host はそのまま）。
type rewrite struct {
	target *url.URL
	base   http.RoundTripper
}

func (rw rewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.URL.Scheme, r2.URL.Host = rw.target.Scheme, rw.target.Host
	r2.Host = r.URL.Host
	return rw.base.RoundTrip(r2)
}

type env struct {
	svc    *Service
	aws    *fakeAWS
	events []Event
	audit  []audit.Record
	mu     sync.Mutex
}

func setup(t *testing.T) *env {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "kdbx", "testdata", "argon2id-aes.kdbx"))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{aws: &fakeAWS{email: "ai@example.com", vault: b, expiresIn: 3600}}
	ts := httptest.NewTLSServer(e.aws)
	t.Cleanup(ts.Close)
	u, _ := url.Parse(ts.URL)
	client := &cognito.Client{HTTP: &http.Client{Transport: rewrite{target: u, base: ts.Client().Transport}}}
	cfg, _ := config.Resolve(config.File{AppURL: "https://app.test/", User: "AI@example.com"})
	e.svc = New(Options{
		Config: cfg, Client: client, CallbackHosts: []string{}, WrongPasswordDelay: time.Millisecond,
		OnEvent: func(ev Event) { e.mu.Lock(); e.events = append(e.events, ev); e.mu.Unlock() },
		Audit:   func(r audit.Record) { e.mu.Lock(); e.audit = append(e.audit, r); e.mu.Unlock() },
	})
	t.Cleanup(e.svc.Close)
	return e
}

func (e *env) login(t *testing.T, code string) error {
	t.Helper()
	u, err := e.svc.StartLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.Parse(u)
	if q.Host != "auth.test" || q.Query().Get("client_id") != "bastion1" || q.Query().Get("prompt") != "login" {
		t.Fatalf("ログインの URL: %s", u)
	}
	return e.svc.CompleteLogin(cognito.CallbackURL + "?code=" + code + "&state=" + q.Query().Get("state"))
}

func TestLoginUnlock(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.svc.Unlock(ctx, password); !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("ログイン前の解錠: %v", err)
	}
	if err := e.login(t, "good-code"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.WaitLogin(ctx); err != nil {
		t.Fatal(err)
	}
	if st := e.svc.Status(); !st.LoggedIn || st.User != "ai@example.com" || !st.Locked {
		t.Fatalf("%+v", st)
	}
	if err := e.svc.Unlock(ctx, "wrong"); !errors.Is(err, kdbx.ErrWrongPassword) {
		t.Fatalf("違うパスワード: %v", err)
	}
	if err := e.svc.Unlock(ctx, password); err != nil {
		t.Fatal(err)
	}
	st := e.svc.Status()
	if st.Locked || *st.Entries != 3 {
		t.Fatalf("%+v", st)
	}
	// S3 へはトークンを送らない
	for _, a := range e.aws.s3Auth {
		if a != "" {
			t.Errorf("S3 に Authorization を送った: %q", a)
		}
	}
	e.svc.Lock("test")
	if !e.svc.Status().Locked {
		t.Fatal("施錠されない")
	}
	all, _ := json.Marshal(e.audit)
	for _, s := range []string{password, "access-ok", "refresh-1", "sig=secret", "gh-secret"} {
		if strings.Contains(string(all), s) {
			t.Errorf("記録に %q が入っている", s)
		}
	}
}

func TestLoginWrongUser(t *testing.T) {
	e := setup(t)
	e.aws.email = "human@example.com"
	err := e.login(t, "good-code")
	if !errors.Is(err, cognito.ErrLogin) || !strings.Contains(err.Error(), "human@example.com") {
		t.Fatalf("違う利用者: %v", err)
	}
	if e.svc.Status().LoggedIn {
		t.Fatal("違う利用者でログインできてしまう")
	}
	if err := e.svc.WaitLogin(context.Background()); err == nil {
		t.Fatal("WaitLogin が成功してしまう")
	}
}

func TestLoginBadState(t *testing.T) {
	e := setup(t)
	if _, err := e.svc.StartLogin(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CompleteLogin(cognito.CallbackURL + "?code=good-code&state=other"); !errors.Is(err, cognito.ErrLogin) {
		t.Fatalf("state 違い: %v", err)
	}
	if e.svc.Status().LoggedIn {
		t.Fatal("ログインできてしまう")
	}
}

func TestExpiredLoginUsesCachedVault(t *testing.T) {
	e := setup(t)
	e.aws.expiresIn = 0 // すぐ期限切れ。リフレッシュも失敗させる
	if err := e.login(t, "good-code"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := e.svc.Unlock(ctx, password); !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("保管庫を一度も取れていないときは、ログインし直しが要る: %v", err)
	}

	e.aws.expiresIn = 3600
	if err := e.login(t, "good-code"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Unlock(ctx, password); err != nil {
		t.Fatal(err)
	}
	e.svc.Lock("test")
	// 取得済みの保管庫があれば、ログインが切れても前の版で解錠できる（警告を出す）
	e.svc.mu.Lock()
	e.svc.session = cognito.NewSession(e.svc.opt.Client, e.svc.app, &cognito.Tokens{AccessToken: "x", ExpiresAt: time.Now()})
	e.svc.mu.Unlock()
	if err := e.svc.Unlock(ctx, password); err != nil {
		t.Fatal(err)
	}
	last := e.events[len(e.events)-2]
	if last.Kind != "warning" {
		t.Errorf("警告が出ていない: %+v", e.events)
	}
	if e.svc.Status().LoggedIn {
		t.Error("リフレッシュできなかったら、ログインし直しにする")
	}
}
