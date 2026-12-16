// Package server は nagi-cli・nagi-extension 向けの HTTP API。
//
// すべての要求に接続用トークン（Authorization: Bearer）を求める。本文は受け付けない。
//
//	GET  /v1/status        解錠中か、項目数、自動ロックの時刻
//	GET  /v1/entries       項目の一覧（値は含めない）。?q=（部分一致）&url=（ホスト）
//	GET  /v1/entries/{id}  項目の値（パスワード・メモ・独自のフィールド）
//	POST /v1/lock          すぐに施錠する
//
// 値を返した要求は、項目の ID とタイトルを取り出しの記録に残す（値は残さない）。
package server

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/perorin0418/nagi-vault/bastion/internal/audit"
	"github.com/perorin0418/nagi-vault/bastion/internal/vault"
)

// Verifier はトークンを照合し、一致したトークンの名前を返す（不一致なら空文字）。
type Verifier interface {
	Verify(token string) string
}

// Deps は API が使うもの。
type Deps struct {
	Tokens Verifier
	Vault  *vault.State
	Audit  audit.Logger
	// LockedMessage は施錠中の応答に入れる、解錠のしかたの案内。
	LockedMessage string
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

const maxQuery = 512

func send(w http.ResponseWriter, status int, body any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

type errBody struct {
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

func bearer(r *http.Request) string {
	v := r.Header.Get("Authorization")
	t, ok := strings.CutPrefix(v, "Bearer ")
	if !ok || t == "" || strings.ContainsAny(t, " \t") {
		return ""
	}
	return t
}

// Handler は API の http.Handler。
func Handler(d Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote, _, _ := net.SplitHostPort(r.RemoteAddr)
		path := r.URL.Path
		client := ""
		if t := bearer(r); t != "" {
			client = d.Tokens.Verify(t)
		}
		record := func(status int, extra audit.Record) {
			rec := audit.Record{"event": "request", "client": nilIfEmpty(client), "remote": remote, "method": r.Method, "path": path, "status": status}
			for k, v := range extra {
				rec[k] = v
			}
			d.Audit(rec)
		}

		// 本文は受け付けない（どの API も本文を使わない）
		if r.ContentLength > 0 || len(r.TransferEncoding) > 0 {
			record(http.StatusRequestEntityTooLarge, nil)
			w.Header().Set("Connection", "close")
			send(w, http.StatusRequestEntityTooLarge, errBody{Error: "request body is not accepted"})
			return
		}
		if client == "" {
			record(http.StatusUnauthorized, nil)
			w.Header().Set("WWW-Authenticate", "Bearer")
			send(w, http.StatusUnauthorized, errBody{Error: "unauthorized"})
			return
		}
		locked := func() {
			record(http.StatusLocked, nil)
			send(w, http.StatusLocked, errBody{Error: "locked", Message: d.LockedMessage})
		}

		id, isEntry := strings.CutPrefix(path, "/v1/entries/")
		switch {
		case path == "/v1/status" && r.Method == http.MethodGet:
			send(w, http.StatusOK, d.Vault.Status())
		case path == "/v1/lock" && r.Method == http.MethodPost:
			d.Vault.Lock("request:" + client)
			record(http.StatusOK, nil)
			send(w, http.StatusOK, map[string]bool{"locked": true})
		case path == "/v1/entries" && r.Method == http.MethodGet:
			q := r.URL.Query()
			f := vault.Filter{Q: q.Get("q"), URL: q.Get("url")}
			if len(f.Q) > maxQuery || len(f.URL) > maxQuery {
				send(w, http.StatusBadRequest, errBody{Error: "query too long"})
				return
			}
			list, err := d.Vault.List(f)
			if errors.Is(err, vault.ErrLocked) {
				locked()
				return
			}
			d.Vault.Touch()
			record(http.StatusOK, audit.Record{"count": len(list)})
			send(w, http.StatusOK, map[string]any{"entries": list})
		case isEntry && !strings.Contains(id, "/") && r.Method == http.MethodGet:
			if !idPattern.MatchString(id) {
				send(w, http.StatusBadRequest, errBody{Error: "invalid id"})
				return
			}
			e, err := d.Vault.Get(id)
			if errors.Is(err, vault.ErrLocked) {
				locked()
				return
			}
			d.Vault.Touch()
			if e == nil {
				record(http.StatusNotFound, audit.Record{"entry": id})
				send(w, http.StatusNotFound, errBody{Error: "entry not found"})
				return
			}
			record(http.StatusOK, audit.Record{"entry": e.ID, "title": e.Title})
			send(w, http.StatusOK, map[string]any{"entry": e})
		case path == "/v1/status" || path == "/v1/lock" || path == "/v1/entries" || (isEntry && !strings.Contains(id, "/")):
			send(w, http.StatusMethodNotAllowed, errBody{Error: "method not allowed"})
		default:
			send(w, http.StatusNotFound, errBody{Error: "not found"})
		}
	})
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// New は時間制限つきの http.Server を作る。
func New(addr string, d Deps) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           Handler(d),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}
