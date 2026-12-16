// Package control は、動いている nagi-bastion を操作するための口（操作用ソケット）。
//
// Unix ドメインソケット（Windows 10 以降にもある）を、本人だけが使える場所（権限 700 のディレクトリ）に置く。
// 要求も応答も 1 行の JSON で、1 回の接続で 1 往復する。マスターパスワードはここを通るので、
// ネットワークには出さない。
package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/perorin0418/nagi-vault/bastion/internal/service"
)

// Request は要求。
type Request struct {
	Op       string `json:"op"` // status・login-start・login-wait・login-complete・unlock・lock
	Password string `json:"password,omitempty"`
	URL      string `json:"url,omitempty"`
}

// Response は応答。
type Response struct {
	OK        bool            `json:"ok"`
	Error     string          `json:"error,omitempty"`
	URL       string          `json:"url,omitempty"`
	Listening bool            `json:"listening,omitempty"`
	Status    *service.Status `json:"status,omitempty"`
}

// Listen は操作用ソケットで待ち受ける。前の起動のソケットが残っていれば消す。
func Listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(filepath.Dir(path), 0o700)
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		_ = c.Close()
		return nil, fmt.Errorf("nagi-bastion はすでに動いています（%s）", path)
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	return ln, nil
}

// Serve は接続ごとに要求を処理する。ln が閉じられたら戻る。
func Serve(ln net.Listener, svc *service.Service) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go handle(c, svc)
	}
}

func handle(c net.Conn, svc *service.Service) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		reply(c, Response{Error: "要求を読めません"})
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
	defer cancel()

	var res Response
	switch req.Op {
	case "status":
		st := svc.Status()
		res = Response{OK: true, Status: &st}
	case "login-start":
		u, err := svc.StartLogin(ctx)
		res = result(err)
		res.URL = u
		res.Listening = svc.CallbackListening()
	case "login-wait":
		res = result(svc.WaitLogin(ctx))
	case "login-complete":
		res = result(svc.CompleteLogin(req.URL))
	case "unlock":
		res = result(svc.Unlock(ctx, req.Password))
	case "lock":
		svc.Lock("control")
		res = Response{OK: true}
	default:
		res = Response{Error: "知らない操作です: " + req.Op}
	}
	reply(c, res)
}

func result(err error) Response {
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true}
}

func reply(c net.Conn, r Response) {
	b, _ := json.Marshal(r)
	_, _ = c.Write(append(b, '\n'))
}

// ErrNotRunning は nagi-bastion が動いていないときに返す。
var ErrNotRunning = errors.New("nagi-bastion が動いていません")

// Call は動いている nagi-bastion に要求を送る。
func Call(ctx context.Context, path string, req Request) (*Response, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("%w（%s）", ErrNotRunning, path)
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var res Response
	if err := json.Unmarshal(line, &res); err != nil {
		return nil, err
	}
	if !res.OK {
		return &res, errors.New(res.Error)
	}
	return &res, nil
}
