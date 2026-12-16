// Package paths は設定・状態・操作用ソケットの置き場所を決める。
//
//	設定（config.json・tokens.json）: Linux は ~/.config/nagi-bastion、Windows は %AppData%\nagi-bastion
//	状態（audit.log）               : Linux は ~/.local/state/nagi-bastion、Windows は %LocalAppData%\nagi-bastion
//	操作用ソケット（control.sock）  : Linux は $XDG_RUNTIME_DIR/nagi-bastion、Windows は %LocalAppData%\nagi-bastion
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

const app = "nagi-bastion"

// ConfigDir は設定の置き場所。環境変数 NAGI_BASTION_CONFIG_DIR で変えられる。
func ConfigDir() (string, error) {
	if d := os.Getenv("NAGI_BASTION_CONFIG_DIR"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, app), nil
}

// StateDir は取り出しの記録などの置き場所。環境変数 NAGI_BASTION_STATE_DIR で変えられる。
func StateDir() (string, error) {
	if d := os.Getenv("NAGI_BASTION_STATE_DIR"); d != "" {
		return d, nil
	}
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LocalAppData"); d != "" {
			return filepath.Join(d, app), nil
		}
	}
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, app), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", app), nil
}

// RuntimeDir は操作用ソケットの置き場所。環境変数 NAGI_BASTION_RUNTIME_DIR で変えられる。
func RuntimeDir() (string, error) {
	if d := os.Getenv("NAGI_BASTION_RUNTIME_DIR"); d != "" {
		return d, nil
	}
	if runtime.GOOS != "windows" {
		if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
			return filepath.Join(d, app), nil
		}
	}
	return StateDir()
}

// ControlSocket は操作用ソケットのパス。
func ControlSocket() (string, error) {
	d, err := RuntimeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "control.sock"), nil
}
