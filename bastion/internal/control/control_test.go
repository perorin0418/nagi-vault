package control

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/perorin0418/nagi-vault/bastion/internal/config"
	"github.com/perorin0418/nagi-vault/bastion/internal/service"
)

func TestRoundTrip(t *testing.T) {
	dir, err := os.MkdirTemp("", "nb") // ソケットのパスは短くする
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "run", "control.sock")
	cfg, _ := config.Resolve(config.File{AppURL: "https://app.test/", User: "ai@example.com"})
	svc := service.New(service.Options{Config: cfg, CallbackHosts: []string{}})
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go Serve(ln, svc)

	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(sock); fi.Mode().Perm() != 0o600 {
			t.Errorf("ソケットの権限 = %v", fi.Mode().Perm())
		}
		if fi, _ := os.Stat(filepath.Dir(sock)); fi.Mode().Perm() != 0o700 {
			t.Errorf("ディレクトリの権限 = %v", fi.Mode().Perm())
		}
	}
	if _, err := Listen(sock); err == nil {
		t.Error("二重に起動できてしまう")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := Call(ctx, sock, Request{Op: "status"})
	if err != nil || res.Status == nil || !res.Status.Locked || res.Status.LoggedIn {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := Call(ctx, sock, Request{Op: "unlock", Password: "x"}); err == nil || err.Error() != service.ErrLoginRequired.Error() {
		t.Fatalf("未ログインの解錠: %v", err)
	}
	if _, err := Call(ctx, sock, Request{Op: "login-complete", URL: "x"}); err == nil {
		t.Fatal("始めていないログインを完了できてしまう")
	}
	if _, err := Call(ctx, sock, Request{Op: "nope"}); err == nil {
		t.Fatal("知らない操作が通る")
	}
	if _, err := Call(ctx, sock, Request{Op: "lock"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, filepath.Join(dir, "none.sock"), Request{Op: "status"}); err == nil {
		t.Fatal("動いていないのに成功する")
	}
}
