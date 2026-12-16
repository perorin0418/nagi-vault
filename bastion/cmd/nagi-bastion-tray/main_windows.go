// nagi-bastion-tray: Windows のタスクトレイに常駐する nagi-bastion。
//
// メニューから、ログイン（ブラウザを開く）・解錠（マスターパスワードの入力画面）・施錠・取り出しの記録を開く・
// Windows の起動時に開始する、を操作する。値を取り出されたときは通知を出す。
// 同時に操作用ソケットも開くので、nagi-bastion login・unlock などのコマンドも使える。
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"fyne.io/systray"
	"github.com/ncruces/zenity"
	"golang.org/x/sys/windows/registry"

	"github.com/perorin0418/nagi-vault/bastion/internal/app"
	"github.com/perorin0418/nagi-vault/bastion/internal/kdbx"
	"github.com/perorin0418/nagi-vault/bastion/internal/service"
)

var version = "dev"

const (
	title  = "nagi-bastion"
	runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
)

func main() {
	systray.Run(onReady, func() {})
}

func notify(msg string) {
	_ = zenity.Notify(msg, zenity.Title(title))
}

func fatal(msg string) {
	_ = zenity.Error(msg, zenity.Title(title))
	os.Exit(1)
}

func openURL(u string) {
	// 既定のブラウザで開く
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
}

func autostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(title)
	return err == nil
}

func setAutostart(on bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		err := k.DeleteValue(title)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(title, `"`+exe+`"`)
}

func onReady() {
	systray.SetIcon(iconLocked)
	systray.SetTitle(title)
	systray.SetTooltip(title + "（起動中）")

	mStatus := systray.AddMenuItem("起動中…", "")
	mStatus.Disable()
	systray.AddSeparator()
	mLogin := systray.AddMenuItem("ログイン…", "AI 用の利用者でログインする（ブラウザが開く）")
	mUnlock := systray.AddMenuItem("解錠…", "マスターパスワードを入力して解錠する")
	mLock := systray.AddMenuItem("施錠", "すぐに施錠する")
	systray.AddSeparator()
	mAudit := systray.AddMenuItem("取り出しの記録を開く", "")
	mAuto := systray.AddMenuItemCheckbox("Windows の起動時に開始", "", autostartEnabled())
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("終了", "施錠して終了する")

	var r *app.Running
	var refreshMu sync.Mutex
	refresh := func() {
		refreshMu.Lock()
		defer refreshMu.Unlock()
		if r == nil {
			return
		}
		st := r.Service.Status()
		var label string
		switch {
		case !st.LoggedIn && !st.HaveVault:
			label = "未ログイン"
		case st.Locked:
			label = "施錠中"
		default:
			label = fmt.Sprintf("解錠中（項目 %d 件）", *st.Entries)
		}
		if st.LoginPending {
			label += "・ログインの途中"
		}
		mStatus.SetTitle(label)
		systray.SetTooltip(title + "：" + label)
		if st.Locked {
			systray.SetIcon(iconLocked)
			mLock.Disable()
		} else {
			systray.SetIcon(iconUnlocked)
			mLock.Enable()
		}
	}

	var err error
	r, err = app.Start(app.Options{
		OnEvent: func(e service.Event) {
			go refresh()
			notify(e.Message)
		},
		OnRetrieve: func(c, t string) { notify(fmt.Sprintf("%s が「%s」を取り出しました", c, t)) },
		OnDenied: func(rem string) {
			notify(fmt.Sprintf("%s からの不正なトークンの要求を拒否しました", rem))
		},
		LockedMessage: "nagi-bastion は施錠中です。ホストのタスクトレイのメニューから解錠してください。",
	})
	if err != nil {
		fatal("起動できませんでした: " + err.Error())
		return
	}
	refresh()
	notify(fmt.Sprintf("%s で待ち受けています。メニューからログインして解錠してください", r.Config.Listen))
	if !r.Config.IsLoopback() {
		notify("注意: ループバック以外で待ち受けています。接続用トークンを持つ相手は、AI 用の保管庫の値を取り出せます")
	}

	login := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		u, err := r.Service.StartLogin(ctx)
		cancel()
		if err != nil {
			_ = zenity.Error(err.Error(), zenity.Title(title))
			return
		}
		refresh()
		openURL(u)
		notify("ブラウザで AI 用の利用者としてログインしてください（人のログイン状態が残っている場合は、プライベートウィンドウで開き直してください）")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
			defer cancel()
			if err := r.Service.WaitLogin(ctx); err != nil {
				_ = zenity.Error(err.Error(), zenity.Title(title))
			}
			refresh()
		}()
	}

	unlock := func() {
		_, pw, err := zenity.Password(zenity.Title(title + "：AI 用の保管庫のマスターパスワード"))
		if err != nil || pw == "" {
			return // 取り消し
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		err = r.Service.Unlock(ctx, pw)
		switch {
		case errors.Is(err, service.ErrLoginRequired):
			_ = zenity.Info("先に AI 用の利用者でログインしてください。ログインの画面を開きます。", zenity.Title(title))
			login()
		case errors.Is(err, kdbx.ErrWrongPassword):
			_ = zenity.Error(err.Error(), zenity.Title(title))
		case err != nil:
			_ = zenity.Error("解錠できませんでした: "+err.Error(), zenity.Title(title))
		}
		refresh()
	}

	go func() {
		for {
			select {
			case <-mLogin.ClickedCh:
				go login()
			case <-mUnlock.ClickedCh:
				go unlock()
			case <-mLock.ClickedCh:
				r.Service.Lock("tray")
				refresh()
			case <-mAudit.ClickedCh:
				_ = exec.Command("notepad.exe", r.AuditFile).Start()
			case <-mAuto.ClickedCh:
				on := !mAuto.Checked()
				if err := setAutostart(on); err != nil {
					_ = zenity.Error("設定できませんでした: "+err.Error(), zenity.Title(title))
					continue
				}
				if on {
					mAuto.Check()
				} else {
					mAuto.Uncheck()
				}
			case <-mQuit.ClickedCh:
				r.Close()
				systray.Quit()
				return
			}
		}
	}()
}
