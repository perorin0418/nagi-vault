package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// unitTemplate は systemd のユーザーのサービス（packaging/nagi-bastion.service と同じ中身。ExecStart だけ置いた場所を指す）。
const unitTemplate = `# nagi-bastion を、ユーザーのサービスとして動かす（nagi-bastion install-service が書いた）。
#   有効にする: systemctl --user enable --now nagi-bastion
#   ログアウトしても動かし続けるには: sudo loginctl enable-linger <ユーザー名>
#   先に config.json と接続用トークン（nagi-bastion token add）を用意しておく（無ければ終了コード 2 で止まり、繰り返さない）
[Unit]
Description=nagi-bastion (AI 用の保管庫を復号して持ち、AI に値を返す)
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
ExecStart=%s run
Restart=on-failure
RestartSec=5
RestartPreventExitStatus=2
# 復号した値をディスクに書き出さない（コアダンプ・スワップを避ける）
LimitCORE=0
MemoryDenyWriteExecute=yes
NoNewPrivileges=yes
LockPersonality=yes
RestrictRealtime=yes
UMask=0077

[Install]
WantedBy=default.target
`

func installService() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	if exe == "/usr/bin/nagi-bastion" {
		say("rpm で入れた nagi-bastion には、ユニット（/usr/lib/systemd/user/nagi-bastion.service）が入っています。install-service は要りません:")
		fmt.Println("  systemctl --user enable --now nagi-bastion")
		fmt.Println("  sudo loginctl enable-linger $USER   # ログアウトしても動かし続ける（一度だけ）")
		return nil
	}
	if strings.ContainsAny(exe, " \t\n\"'\\%") {
		return fmt.Errorf("実行ファイルの場所に空白や記号が含まれています。別の場所に置いてください: %s", exe)
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		base = filepath.Join(home, ".config")
	}
	dir := filepath.Join(base, "systemd", "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	unit := filepath.Join(dir, "nagi-bastion.service")
	if err := os.WriteFile(unit, []byte(fmt.Sprintf(unitTemplate, exe)), 0o644); err != nil {
		return err
	}
	say("%s を置きました。次のコマンドで常駐させます:", unit)
	fmt.Println("  systemctl --user daemon-reload")
	fmt.Println("  systemctl --user enable --now nagi-bastion")
	fmt.Println("  sudo loginctl enable-linger $USER   # ログアウトしても動かし続ける（一度だけ）")
	fmt.Println("  journalctl --user -u nagi-bastion -f # ログを見る")
	return nil
}
