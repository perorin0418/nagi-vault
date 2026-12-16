// nagi-bastion: AI 用の保管庫を、ホスト側でメモリの上だけで復号して持つ常駐プログラム（docs/ai-access.md）。
//
// Linux では systemd のユーザーのサービスとして run を動かし、login・unlock などで操作する。
// Windows では nagi-bastion-tray（タスクトレイ）を使う。このコマンドの login・unlock なども使える。
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/perorin0418/nagi-vault/bastion/internal/app"
	"github.com/perorin0418/nagi-vault/bastion/internal/control"
	"github.com/perorin0418/nagi-vault/bastion/internal/paths"
	"github.com/perorin0418/nagi-vault/bastion/internal/service"
	"github.com/perorin0418/nagi-vault/bastion/internal/tokens"
)

// version はビルド時に -ldflags "-X main.version=..." で入れる。
var version = "dev"

const usage = `使い方:
  nagi-bastion run                    常駐する（systemd のサービスから動かす）
  nagi-bastion login                  AI 用の利用者でログインする（ブラウザで開く URL を表示する）
  nagi-bastion unlock                 マスターパスワードを入力して解錠する
  nagi-bastion lock                   すぐに施錠する
  nagi-bastion status                 状態を見る
  nagi-bastion token add <名前>       接続用トークンを作る（表示は一度だけ）
  nagi-bastion token list
  nagi-bastion token remove <名前>
  nagi-bastion install-service        systemd のユーザーのサービスを置く（Linux）
  nagi-bastion version
`

func say(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Print(usage)
		return
	}
	var err error
	switch args[0] {
	case "run":
		err = run()
	case "login":
		err = login()
	case "unlock":
		err = unlock()
	case "lock":
		_, err = call(control.Request{Op: "lock"}, 10*time.Second)
		if err == nil {
			say("施錠しました")
		}
	case "status":
		err = status()
	case "token":
		err = tokenCmd(args[1:])
	case "install-service":
		err = installService()
	case "version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		say("エラー: %v", err)
		if errors.Is(err, app.ErrSetup) {
			os.Exit(2) // systemd の RestartPreventExitStatus=2 で、繰り返し起動しない
		}
		os.Exit(1)
	}
}

func lockedMessage() string {
	if runtime.GOOS == "windows" {
		return "nagi-bastion は施錠中です。ホストのタスクトレイのメニューか nagi-bastion unlock で解錠してください。"
	}
	return "nagi-bastion は施錠中です。ホストで nagi-bastion unlock を実行してください。"
}

func run() error {
	r, err := app.Start(app.Options{
		OnEvent:       func(e service.Event) { say("%s", e.Message) },
		OnRetrieve:    func(c, t string) { say("[取り出し] %s が「%s」を取り出しました", c, t) },
		OnDenied:      func(rem string) { say("[拒否] %s からトークンなし・不正なトークンの要求", rem) },
		LockedMessage: lockedMessage(),
	})
	if err != nil {
		return err
	}
	say("nagi-bastion %s: %s で待ち受けています（取り出しの記録: %s）", version, r.Config.Listen, r.AuditFile)
	if !r.Config.IsLoopback() {
		say("注意: ループバック以外で待ち受けています。接続用トークンを持つ相手は、AI 用の保管庫の値を取り出せます")
	}
	say("ログインと解錠は、別の端末で nagi-bastion login・nagi-bastion unlock を実行してください")

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	r.Close()
	say("終了しました")
	return nil
}

func call(req control.Request, timeout time.Duration) (*control.Response, error) {
	sock, err := paths.ControlSocket()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return control.Call(ctx, sock, req)
}

func login() error {
	res, err := call(control.Request{Op: "login-start"}, 30*time.Second)
	if err != nil {
		return err
	}
	say("ブラウザで次の URL を開き、AI 用の利用者でログインしてください（プライベートウィンドウを推奨）:")
	fmt.Println(res.URL)
	if res.Listening {
		say("ログインすると http://localhost:7661/callback に戻ります。戻り先に届かない場合（ブラウザが別のマシンなど）は、ブラウザのアドレス欄の URL をここに貼り付けて Enter を押してください。")
	} else {
		say("ポート 7661 で待ち受けられませんでした。ログイン後、ブラウザのアドレス欄の URL（届かないページになります）をここに貼り付けて Enter を押してください。")
	}

	done := make(chan error, 1)
	go func() {
		_, err := call(control.Request{Op: "login-wait"}, 11*time.Minute)
		done <- err
	}()
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 0, 8192), 8192)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			if _, err := call(control.Request{Op: "login-complete", URL: line}, time.Minute); err != nil {
				say("%v", err)
				continue
			}
			return
		}
	}()
	if err := <-done; err != nil {
		return err
	}
	say("ログインしました。続けて nagi-bastion unlock で解錠してください")
	return nil
}

func unlock() error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("マスターパスワードは端末から入力してください（標準入力が端末ではありません）")
	}
	fmt.Fprint(os.Stderr, "AI 用の保管庫のマスターパスワード: ")
	pw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	if len(pw) == 0 {
		return errors.New("マスターパスワードが空です")
	}
	_, err = call(control.Request{Op: "unlock", Password: string(pw)}, 2*time.Minute)
	if err != nil {
		return err
	}
	st, err := call(control.Request{Op: "status"}, 10*time.Second)
	if err == nil && st.Status != nil && st.Status.Entries != nil {
		say("解錠しました（項目 %d 件。%v 分使われなければ施錠します）", *st.Status.Entries, st.Status.IdleLockMinutes)
	} else {
		say("解錠しました")
	}
	return nil
}

func status() error {
	res, err := call(control.Request{Op: "status"}, 10*time.Second)
	if err != nil {
		return err
	}
	st := res.Status
	switch {
	case !st.LoggedIn && !st.HaveVault:
		fmt.Println("未ログイン（nagi-bastion login でログインしてください）")
	case st.Locked:
		fmt.Println("施錠中（nagi-bastion unlock で解錠してください）")
	default:
		fmt.Printf("解錠中（項目 %d 件。自動ロック %s）\n", *st.Entries, *st.LockAt)
	}
	if st.User != "" {
		fmt.Printf("利用者: %s\n", st.User)
	}
	if st.LoginPending {
		fmt.Println("ログインの途中です")
	}
	return nil
}

func tokenCmd(args []string) error {
	dir, err := paths.ConfigDir()
	if err != nil {
		return err
	}
	store, err := tokens.Load(filepath.Join(dir, "tokens.json"))
	if err != nil {
		return err
	}
	switch {
	case len(args) == 2 && args[0] == "add":
		t, err := store.Add(args[1])
		if err != nil {
			return err
		}
		say("トークン「%s」を作りました。次の値は二度と表示しません。使う側（nagi-cli など）に設定してください:", args[1])
		fmt.Println(t)
	case len(args) == 1 && args[0] == "list":
		if len(store.List()) == 0 {
			say("トークンはありません（nagi-bastion token add <名前> で作れます）")
		}
		for _, r := range store.List() {
			fmt.Printf("%s\t%s\n", r.Name, r.CreatedAt)
		}
	case len(args) == 2 && args[0] == "remove":
		ok, err := store.Remove(args[1])
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("トークン「%s」はありません", args[1])
		}
		say("トークン「%s」を消しました。動いている nagi-bastion は、起動し直すまで古い一覧を使います", args[1])
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	return nil
}
