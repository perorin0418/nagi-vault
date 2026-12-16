// Package app は nagi-bastion の起動（設定・トークン・記録・HTTP API・操作用ソケット）をまとめる。
// Linux のサービス（nagi-bastion run）と Windows のタスクトレイ（nagi-bastion-tray）が使う。
package app

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"

	"github.com/perorin0418/nagi-vault/bastion/internal/audit"
	"github.com/perorin0418/nagi-vault/bastion/internal/config"
	"github.com/perorin0418/nagi-vault/bastion/internal/control"
	"github.com/perorin0418/nagi-vault/bastion/internal/paths"
	"github.com/perorin0418/nagi-vault/bastion/internal/server"
	"github.com/perorin0418/nagi-vault/bastion/internal/service"
	"github.com/perorin0418/nagi-vault/bastion/internal/tokens"
)

// ErrSetup は、設定やトークンが無くて起動できないときに返す（サービスは繰り返し起動しない）。
var ErrSetup = errors.New("nagi-bastion の準備ができていません")

// Running は動いている nagi-bastion。
type Running struct {
	Config    config.Config
	Service   *service.Service
	AuditFile string
	http      *http.Server
	control   net.Listener
}

// Options は起動の設定。
type Options struct {
	// OnEvent はログイン・解錠・施錠などの出来事を受け取る。
	OnEvent func(service.Event)
	// OnRetrieve は値を返したときに呼ばれる（トークンの名前と項目のタイトル）。
	OnRetrieve func(client, title string)
	// OnDenied はトークンが無い・違う要求を拒んだときに呼ばれる（接続元）。
	OnDenied func(remote string)
	// LockedMessage は施錠中の応答に入れる、解錠のしかたの案内。
	LockedMessage string
}

// Start は設定を読み、HTTP API と操作用ソケットで待ち受ける。
func Start(o Options) (*Running, error) {
	cdir, err := paths.ConfigDir()
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(cdir)
	if err != nil {
		if errors.Is(err, config.ErrNotConfigured) {
			return nil, fmt.Errorf("%w: %v", ErrSetup, err)
		}
		return nil, err
	}
	tok, err := tokens.Load(filepath.Join(cdir, "tokens.json"))
	if err != nil {
		return nil, err
	}
	if len(tok.List()) == 0 {
		return nil, fmt.Errorf("%w: 接続用トークンがありません。先に nagi-bastion token add cli などで作ってください", ErrSetup)
	}

	sdir, err := paths.StateDir()
	if err != nil {
		return nil, err
	}
	auditFile := filepath.Join(sdir, "audit.log")
	logger, err := audit.File(auditFile, func(r audit.Record) {
		if r["event"] != "request" {
			return
		}
		if t, ok := r["title"].(string); ok && o.OnRetrieve != nil {
			c, _ := r["client"].(string)
			o.OnRetrieve(c, t)
		}
		if r["status"] == 401 && o.OnDenied != nil {
			rem, _ := r["remote"].(string)
			o.OnDenied(rem)
		}
	})
	if err != nil {
		return nil, err
	}

	svc := service.New(service.Options{Config: cfg, Audit: logger, OnEvent: o.OnEvent})

	sock, err := paths.ControlSocket()
	if err != nil {
		return nil, err
	}
	cl, err := control.Listen(sock)
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		_ = cl.Close()
		return nil, fmt.Errorf("%s で待ち受けられません: %v", cfg.Listen, err)
	}
	hs := server.New(cfg.Listen, server.Deps{Tokens: tok, Vault: svc.Vault(), Audit: logger, LockedMessage: o.LockedMessage})
	go func() { _ = hs.Serve(ln) }()
	go control.Serve(cl, svc)

	logger(audit.Record{"event": "start", "listen": cfg.Listen})
	return &Running{Config: cfg, Service: svc, AuditFile: auditFile, http: hs, control: cl}, nil
}

// Close は施錠して、待ち受けを止める。
func (r *Running) Close() {
	r.Service.Close()
	_ = r.http.Close()
	_ = r.control.Close()
}
