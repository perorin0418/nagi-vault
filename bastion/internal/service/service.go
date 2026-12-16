// Package service は nagi-bastion の本体。ログイン・保管庫の取得・解錠・施錠をまとめる。
//
// Linux のサービス（操作は nagi-bastion login・unlock などのコマンドから、操作用ソケット経由）と、
// Windows のタスクトレイ（操作はメニューから）の両方が、これを使う。
package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/perorin0418/nagi-vault/bastion/internal/audit"
	"github.com/perorin0418/nagi-vault/bastion/internal/cognito"
	"github.com/perorin0418/nagi-vault/bastion/internal/config"
	"github.com/perorin0418/nagi-vault/bastion/internal/kdbx"
	"github.com/perorin0418/nagi-vault/bastion/internal/vault"
)

var (
	// ErrLoginRequired はログインしていない（保管庫をまだ取得していない）ときに返す。
	ErrLoginRequired = errors.New("先に AI 用の利用者でログインしてください")
	// ErrNoLogin はログインを始めていないのに、完了させようとしたときに返す。
	ErrNoLogin = errors.New("ログインを始めていません")
)

const loginTimeout = 10 * time.Minute

// Event は画面（タスクトレイ）に知らせる出来事。
type Event struct {
	Kind    string // login・unlock・lock・warning
	Message string
}

// Options は Service の設定。
type Options struct {
	Config  config.Config
	Audit   audit.Logger
	Client  *cognito.Client
	OnEvent func(Event)
	// CallbackHosts はログインの戻り先を待ち受けるアドレス（テストで差し替える）。
	CallbackHosts []string
	// CallbackPort はログインの戻り先のポート（テストで差し替える）。
	CallbackPort int
	// WrongPasswordDelay はマスターパスワード違いのときに待つ時間。
	WrongPasswordDelay time.Duration
}

// Status は状態。
type Status struct {
	vault.Status
	LoggedIn     bool   `json:"loggedIn"`
	User         string `json:"user"`
	LoginPending bool   `json:"loginPending"`
	HaveVault    bool   `json:"haveVault"`
}

type loginAttempt struct {
	pkce    cognito.PKCE
	url     string
	done    chan struct{}
	err     error
	once    sync.Once
	servers []*http.Server
}

// Service は nagi-bastion の本体。
type Service struct {
	opt      Options
	vault    *vault.State
	mu       sync.Mutex
	unlockMu sync.Mutex
	app      *cognito.AppConfig
	session  *cognito.Session
	user     string
	cached   []byte
	etag     string
	login    *loginAttempt
}

// New は施錠・未ログインの状態で作る。
func New(opt Options) *Service {
	if opt.Client == nil {
		opt.Client = &cognito.Client{}
	}
	if opt.OnEvent == nil {
		opt.OnEvent = func(Event) {}
	}
	if opt.Audit == nil {
		opt.Audit = func(audit.Record) {}
	}
	if opt.CallbackHosts == nil {
		opt.CallbackHosts = []string{"127.0.0.1", "::1"}
	}
	if opt.CallbackPort == 0 {
		opt.CallbackPort = cognito.CallbackPort
	}
	if opt.WrongPasswordDelay == 0 {
		opt.WrongPasswordDelay = time.Second
	}
	s := &Service{opt: opt}
	s.vault = vault.New(opt.Config.IdleLockMinutes, func(reason string) {
		s.opt.Audit(audit.Record{"event": "lock", "reason": reason})
		msg := "施錠しました"
		if reason == "idle" {
			msg = fmt.Sprintf("%v 分使われなかったため施錠しました", opt.Config.IdleLockMinutes)
		}
		s.opt.OnEvent(Event{Kind: "lock", Message: msg})
	})
	return s
}

// Vault は保管庫の状態（HTTP API が使う）。
func (s *Service) Vault() *vault.State { return s.vault }

// Status は状態。
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := false
	if s.login != nil {
		select {
		case <-s.login.done:
		default:
			pending = true
		}
	}
	return Status{Status: s.vault.Status(), LoggedIn: s.session != nil, User: s.user, LoginPending: pending, HaveVault: s.cached != nil}
}

func (s *Service) appConfig(ctx context.Context) (*cognito.AppConfig, error) {
	s.mu.Lock()
	a := s.app
	s.mu.Unlock()
	if a != nil {
		return a, nil
	}
	a, err := s.opt.Client.FetchAppConfig(ctx, s.opt.Config.AppURL)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.app = a
	s.mu.Unlock()
	return a, nil
}

const doneHTML = `<!doctype html><meta charset="utf-8"><title>nagi-bastion</title><p>ログインしました。このタブを閉じてください。</p>`
const failHTML = `<!doctype html><meta charset="utf-8"><title>nagi-bastion</title><p>ログインに失敗しました。nagi-bastion の表示を確認してください。</p>`

// StartLogin はログインを始め、ブラウザで開く URL を返す。
// ログインの途中なら、同じ URL を返す。戻り先（http://localhost:7661/callback）を待ち受ける。
func (s *Service) StartLogin(ctx context.Context) (string, error) {
	a, err := s.appConfig(ctx)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.login != nil {
		select {
		case <-s.login.done:
		default:
			u := s.login.url
			s.mu.Unlock()
			return u, nil
		}
	}
	p := cognito.NewPKCE()
	at := &loginAttempt{pkce: p, url: cognito.AuthorizeURL(a, p), done: make(chan struct{})}
	s.login = at
	s.mu.Unlock()

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		code, err := cognito.ParseCallback(r.URL.RawQuery, p.State)
		if err == nil {
			err = s.finishLogin(at, code)
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(failHTML))
			return
		}
		_, _ = w.Write([]byte(doneHTML))
	})
	for _, h := range s.opt.CallbackHosts {
		ln, err := net.Listen("tcp", net.JoinHostPort(h, strconv.Itoa(s.opt.CallbackPort)))
		if err != nil {
			continue // ::1 が使えない環境もある。使えなければ URL の貼り付けで完了させる
		}
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		at.servers = append(at.servers, srv)
		go func() { _ = srv.Serve(ln) }()
	}
	time.AfterFunc(loginTimeout, func() { s.endLogin(at, errors.New("ログインの待ち時間（10 分）を過ぎました")) })
	return at.url, nil
}

// CallbackListening はログインの戻り先を待ち受けているか（待ち受けられなければ URL の貼り付けが要る）。
func (s *Service) CallbackListening() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.login != nil && len(s.login.servers) > 0
}

// CompleteLogin は、ブラウザのアドレス欄からコピーした戻り先の URL でログインを完了させる。
func (s *Service) CompleteLogin(pasted string) error {
	s.mu.Lock()
	at := s.login
	s.mu.Unlock()
	if at == nil {
		return ErrNoLogin
	}
	code, err := cognito.ParseCallback(pasted, at.pkce.State)
	if err != nil {
		return err
	}
	return s.finishLogin(at, code)
}

// WaitLogin はログインが終わるまで待つ。
func (s *Service) WaitLogin(ctx context.Context) error {
	s.mu.Lock()
	at := s.login
	s.mu.Unlock()
	if at == nil {
		return ErrNoLogin
	}
	select {
	case <-at.done:
		return at.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) finishLogin(at *loginAttempt, code string) error {
	select {
	case <-at.done:
		return at.err
	default:
	}
	s.mu.Lock()
	a := s.app
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t, err := s.opt.Client.ExchangeCode(ctx, a, code, at.pkce.Verifier)
	if err == nil {
		err = cognito.CheckUser(t, s.opt.Config.User)
	}
	if err != nil {
		s.opt.Audit(audit.Record{"event": "login-failed"})
		s.endLogin(at, err)
		return err
	}
	s.mu.Lock()
	s.session = cognito.NewSession(s.opt.Client, a, t)
	s.user = cognito.Email(t.IDToken)
	s.mu.Unlock()
	s.opt.Audit(audit.Record{"event": "login", "user": s.opt.Config.User})
	s.endLogin(at, nil)
	s.opt.OnEvent(Event{Kind: "login", Message: s.opt.Config.User + " としてログインしました"})
	return nil
}

func (s *Service) endLogin(at *loginAttempt, err error) {
	at.once.Do(func() {
		at.err = err
		close(at.done)
		for _, srv := range at.servers {
			go func() { _ = srv.Close() }()
		}
	})
}

// refreshVault は最新の保管庫を取る。取れなければ、前に取得した版を使う。
func (s *Service) refreshVault(ctx context.Context) error {
	s.mu.Lock()
	sess := s.session
	haveCached := s.cached != nil
	s.mu.Unlock()

	token := ""
	if sess != nil {
		token = sess.AccessToken(ctx)
	}
	if token == "" {
		if !haveCached {
			return ErrLoginRequired
		}
		s.mu.Lock()
		if sess != nil {
			s.session = nil // リフレッシュできなかった。次はログインし直す
		}
		s.mu.Unlock()
		s.opt.OnEvent(Event{Kind: "warning", Message: "ログインの有効期限が切れたため、前に取得した保管庫を使います"})
		return nil
	}
	b, etag, err := s.opt.Client.DownloadVault(ctx, s.opt.Config.AppURL, token)
	if err != nil {
		if !haveCached {
			return err
		}
		s.opt.OnEvent(Event{Kind: "warning", Message: "最新の保管庫を取得できませんでした（" + err.Error() + "）。前に取得した版を使います"})
		return nil
	}
	s.mu.Lock()
	s.cached, s.etag = b, etag
	s.mu.Unlock()
	s.opt.Audit(audit.Record{"event": "download", "etag": etag, "bytes": len(b)})
	return nil
}

// Unlock は最新の保管庫を取得し、マスターパスワードで解錠する。
func (s *Service) Unlock(ctx context.Context, password string) error {
	s.unlockMu.Lock()
	defer s.unlockMu.Unlock()
	if err := s.refreshVault(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	data, etag := s.cached, s.etag
	s.mu.Unlock()
	db, err := kdbx.Open(data, password)
	if errors.Is(err, kdbx.ErrWrongPassword) {
		s.opt.Audit(audit.Record{"event": "unlock-failed"})
		time.Sleep(s.opt.WrongPasswordDelay)
		return err
	}
	if err != nil {
		return err
	}
	s.vault.Unlock(db)
	n := len(db.Entries())
	s.opt.Audit(audit.Record{"event": "unlock", "etag": etag, "entries": n})
	s.opt.OnEvent(Event{Kind: "unlock", Message: fmt.Sprintf("解錠しました（項目 %d 件。%v 分使われなければ施錠します）", n, s.opt.Config.IdleLockMinutes)})
	return nil
}

// Lock はすぐに施錠する。
func (s *Service) Lock(reason string) {
	s.vault.Lock(reason)
}

// Close はログインの待ち受けを止め、施錠する。
func (s *Service) Close() {
	s.mu.Lock()
	at := s.login
	s.mu.Unlock()
	if at != nil {
		s.endLogin(at, errors.New("終了しました"))
	}
	s.vault.Lock("shutdown")
}
