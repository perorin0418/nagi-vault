// Package cognito は nagi-vault の Cognito（マネージドログイン、認可コードフロー + PKCE）と API を使う。
//
// 人がブラウザで AI 用の利用者としてログインする。戻り先は http://localhost:7661/callback
// （infra/lib/nagi-vault-stack.ts の BASTION_CALLBACK_URL と合わせる）。
// トークンはメモリにだけ置く（ファイルに書かない）。
package cognito

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	CallbackPort = 7661
	CallbackURL  = "http://localhost:7661/callback"
)

// AppConfig は nagi-vault の画面が配信する config.json の、nagi-bastion が使う部分。
type AppConfig struct {
	Region          string `json:"region"`
	UserPoolID      string `json:"userPoolId"`
	CognitoDomain   string `json:"cognitoDomain"`
	BastionClientID string `json:"bastionClientId"`
}

// Tokens は Cognito のトークン。
type Tokens struct {
	AccessToken  string
	IDToken      string
	RefreshToken string
	ExpiresAt    time.Time
}

// Error は Cognito・nagi-vault の API の失敗。Status は HTTP の状態（接続できなければ 0）。
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

var (
	domainPattern   = regexp.MustCompile(`^[a-z0-9.-]+$`)
	clientIDPattern = regexp.MustCompile(`^[0-9A-Za-z]{1,128}$`)
	codePattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,512}$`)
)

// Client は HTTP の送り先（テストで差し替える）。
type Client struct {
	HTTP *http.Client
}

func (c *Client) http() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (c *Client) do(req *http.Request, what string) (*http.Response, error) {
	res, err := c.http().Do(req)
	if err != nil {
		// 署名付き URL の中身（署名）はエラーに出さない。接続先のホスト名だけを出す
		var detail string
		var ue *url.Error
		if errors.As(err, &ue) {
			detail = ue.Err.Error()
		} else {
			detail = err.Error()
		}
		return nil, &Error{Message: fmt.Sprintf("%sに接続できません（%s: %s）", what, req.URL.Host, detail)}
	}
	return res, nil
}

// FetchAppConfig は画面が配信している config.json から、Cognito の設定を読む。
func (c *Client) FetchAppConfig(ctx context.Context, appURL string) (*AppConfig, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, appURL+"config.json", nil)
	if err != nil {
		return nil, err
	}
	res, err := c.do(req, "nagi-vault の画面")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &Error{Status: res.StatusCode, Message: fmt.Sprintf("config.json を取得できません（%d）", res.StatusCode)}
	}
	var a AppConfig
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&a); err != nil {
		return nil, &Error{Message: "config.json を読めません"}
	}
	if !domainPattern.MatchString(a.CognitoDomain) {
		return nil, &Error{Message: "config.json に cognitoDomain がありません"}
	}
	if !clientIDPattern.MatchString(a.BastionClientID) {
		return nil, &Error{Message: "config.json に bastionClientId がありません。nagi-bastion 用のアプリクライアントを追加した版の infra をデプロイしてください"}
	}
	return &a, nil
}

// PKCE は認可コードフローの一回分の値。
type PKCE struct {
	Verifier  string
	Challenge string
	State     string
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewPKCE は新しい PKCE の値を作る。
func NewPKCE() PKCE {
	v := randomString(48)
	sum := sha256.Sum256([]byte(v))
	return PKCE{Verifier: v, Challenge: base64.RawURLEncoding.EncodeToString(sum[:]), State: randomString(24)}
}

// AuthorizeURL はログイン画面の URL。
func AuthorizeURL(a *AppConfig, p PKCE) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {a.BastionClientID},
		"redirect_uri":          {CallbackURL},
		"scope":                 {"openid email"},
		"state":                 {p.State},
		"code_challenge":        {p.Challenge},
		"code_challenge_method": {"S256"},
		// ブラウザに人のログイン状態が残っていても、ログイン画面を出させる
		"prompt": {"login"},
	}
	return "https://" + a.CognitoDomain + "/oauth2/authorize?" + q.Encode()
}

// ErrLogin はログインの失敗。
var ErrLogin = errors.New("ログインに失敗しました")

// ParseCallback は戻り先の URL（またはクエリ文字列）から認可コードを取り出す。
func ParseCallback(input, expectedState string) (string, error) {
	s := strings.TrimSpace(input)
	var q url.Values
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("%w: URL を読み取れません", ErrLogin)
		}
		q = u.Query()
	} else {
		var err error
		q, err = url.ParseQuery(strings.TrimPrefix(s, "?"))
		if err != nil {
			return "", fmt.Errorf("%w: URL を読み取れません", ErrLogin)
		}
	}
	if e := q.Get("error"); e != "" {
		return "", fmt.Errorf("%w（%s）", ErrLogin, e)
	}
	if q.Get("state") != expectedState {
		return "", fmt.Errorf("%w: ログインの状態が一致しません。もう一度ログインしてください", ErrLogin)
	}
	code := q.Get("code")
	if !codePattern.MatchString(code) {
		return "", fmt.Errorf("%w: URL に認可コードがありません", ErrLogin)
	}
	return code, nil
}

func (c *Client) tokenRequest(ctx context.Context, a *AppConfig, form url.Values) (*Tokens, error) {
	form.Set("client_id", a.BastionClientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+a.CognitoDomain+"/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.do(req, "Cognito")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &Error{Status: res.StatusCode, Message: fmt.Sprintf("トークンを取得できません（%d）", res.StatusCode)}
	}
	var j struct {
		AccessToken  string `json:"access_token"`
		IDToken      string `json:"id_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&j); err != nil || j.AccessToken == "" {
		return nil, &Error{Message: "トークンの応答を読めません"}
	}
	t := &Tokens{AccessToken: j.AccessToken, IDToken: j.IDToken, RefreshToken: j.RefreshToken, ExpiresAt: time.Now().Add(time.Duration(j.ExpiresIn) * time.Second)}
	if t.RefreshToken == "" {
		t.RefreshToken = form.Get("refresh_token")
	}
	return t, nil
}

// ExchangeCode は認可コードをトークンに交換する。
func (c *Client) ExchangeCode(ctx context.Context, a *AppConfig, code, verifier string) (*Tokens, error) {
	return c.tokenRequest(ctx, a, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {CallbackURL}, "code_verifier": {verifier}})
}

// Refresh はリフレッシュトークンでトークンを取り直す。
func (c *Client) Refresh(ctx context.Context, a *AppConfig, refreshToken string) (*Tokens, error) {
	return c.tokenRequest(ctx, a, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

// Email は ID トークンの email。
// トークンは Cognito のトークン発行口から TLS で直接受け取ったものなので、署名は検証しない。
func Email(idToken string) string {
	parts := strings.Split(idToken, ".")
	if len(parts) < 2 {
		return ""
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var c struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return c.Email
}

// CheckUser はログインした利用者が、設定した AI 用の利用者か確かめる。
func CheckUser(t *Tokens, expected string) error {
	got := Email(t.IDToken)
	if got == "" || !strings.EqualFold(got, expected) {
		if got == "" {
			got = "不明"
		}
		return fmt.Errorf("%w: 設定した利用者（%s）と違う利用者（%s）でログインしました。ブラウザのプライベートウィンドウなどで、AI 用の利用者としてログインし直してください", ErrLogin, expected, got)
	}
	return nil
}

// Session はトークンを持ち、期限が近ければリフレッシュする。
type Session struct {
	mu     sync.Mutex
	client *Client
	app    *AppConfig
	tokens *Tokens
}

// NewSession はトークンを持つ Session を作る。
func NewSession(c *Client, a *AppConfig, t *Tokens) *Session {
	return &Session{client: c, app: a, tokens: t}
}

// AccessToken は有効なアクセストークン。リフレッシュできなければ空文字（ログインし直しが要る）。
func (s *Session) AccessToken(ctx context.Context) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tokens == nil {
		return ""
	}
	if time.Now().Before(s.tokens.ExpiresAt.Add(-time.Minute)) {
		return s.tokens.AccessToken
	}
	if s.tokens.RefreshToken == "" {
		return ""
	}
	t, err := s.client.Refresh(ctx, s.app, s.tokens.RefreshToken)
	if err != nil {
		var ce *Error
		if errors.As(err, &ce) && ce.Status != 0 {
			s.tokens = nil // 拒否された（期限切れ）。接続できないだけなら持ち続ける
		}
		return ""
	}
	s.tokens = t
	return t.AccessToken
}

// DownloadVault は AI 用の保管庫（暗号化済みの kdbx）を取ってくる。
// 画面と同じく、API から署名付き URL をもらって S3 から直接取得する（docs/verification.md 5 章）。
func (c *Client) DownloadVault(ctx context.Context, appURL, accessToken string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, appURL+"api/vault", nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	res, err := c.do(req, "nagi-vault の API")
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return nil, "", &Error{Status: 401, Message: "ログインの有効期限が切れました"}
	case res.StatusCode == http.StatusNotFound:
		return nil, "", &Error{Status: 404, Message: "AI 用の保管庫がまだありません。nagi-vault の画面で、AI 用の利用者でログインして保管庫を作ってください"}
	case res.StatusCode != http.StatusOK:
		return nil, "", &Error{Status: res.StatusCode, Message: fmt.Sprintf("保管庫の情報を取得できません（%d）", res.StatusCode)}
	}
	var meta struct {
		DownloadURL string `json:"downloadUrl"`
		MaxBytes    int64  `json:"maxBytes"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&meta); err != nil || !strings.HasPrefix(meta.DownloadURL, "https://") {
		return nil, "", &Error{Message: "保管庫の取得先が不正です"}
	}
	if meta.MaxBytes <= 0 {
		meta.MaxBytes = 64 << 20
	}

	freq, err := http.NewRequestWithContext(ctx, http.MethodGet, meta.DownloadURL, nil)
	if err != nil {
		return nil, "", &Error{Message: "保管庫の取得先が不正です"}
	}
	fres, err := c.do(freq, "保管庫の取得先")
	if err != nil {
		return nil, "", err
	}
	defer fres.Body.Close()
	if fres.StatusCode != http.StatusOK {
		return nil, "", &Error{Status: fres.StatusCode, Message: fmt.Sprintf("保管庫を取得できません（%d）", fres.StatusCode)}
	}
	etag := fres.Header.Get("ETag")
	if etag == "" {
		return nil, "", &Error{Message: "ETag を読み取れませんでした"}
	}
	b, err := io.ReadAll(io.LimitReader(fres.Body, meta.MaxBytes+1))
	if err != nil {
		return nil, "", &Error{Message: "保管庫を取得できません: " + err.Error()}
	}
	if int64(len(b)) > meta.MaxBytes {
		return nil, "", &Error{Status: 413, Message: "保管庫が上限を超えています"}
	}
	return b, etag, nil
}
