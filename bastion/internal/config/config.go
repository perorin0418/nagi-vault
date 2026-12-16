// Package config は nagi-bastion の設定（<設定の置き場所>/config.json）を読む。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	DefaultPort            = 7660
	DefaultIdleLockMinutes = 15
)

// Config は nagi-bastion の設定。
type Config struct {
	// AppURL は nagi-vault の画面の URL（末尾は /）。
	AppURL string
	// User は AI 用の保管庫の利用者のメールアドレス。違う利用者でログインしたら止める。
	User string
	// Listen は待ち受けるアドレスとポート。
	Listen string
	// IdleLockMinutes は、使われない時間がこの分数を超えたら施錠する。
	IdleLockMinutes float64
}

// File は config.json の形。
type File struct {
	AppURL          string   `json:"appUrl"`
	User            string   `json:"user"`
	Listen          string   `json:"listen"`
	IdleLockMinutes *float64 `json:"idleLockMinutes"`
}

// ErrNotConfigured は設定ファイルが無い・必要な項目が無いときに返す。
var ErrNotConfigured = errors.New("nagi-bastion の設定がありません")

// Resolve は既定値を補い、値を確かめる。
func Resolve(f File) (Config, error) {
	if strings.TrimSpace(f.AppURL) == "" {
		return Config{}, fmt.Errorf("%w: appUrl（nagi-vault の画面の URL）を設定してください", ErrNotConfigured)
	}
	u, err := url.Parse(strings.TrimSpace(f.AppURL))
	if err != nil || u.Host == "" {
		return Config{}, fmt.Errorf("appUrl が URL になっていません: %s", f.AppURL)
	}
	if u.Scheme != "https" {
		return Config{}, errors.New("appUrl は https にしてください")
	}
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	u.RawQuery, u.Fragment = "", ""

	user := strings.TrimSpace(f.User)
	if user == "" {
		return Config{}, fmt.Errorf("%w: user（AI 用の保管庫の利用者のメールアドレス）を設定してください", ErrNotConfigured)
	}

	listen := strings.TrimSpace(f.Listen)
	if listen == "" {
		listen = net.JoinHostPort("127.0.0.1", strconv.Itoa(DefaultPort))
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil || host == "" {
		return Config{}, fmt.Errorf("listen の形式が違います（例: 127.0.0.1:%d）: %s", DefaultPort, listen)
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return Config{}, fmt.Errorf("ポート番号が範囲外です: %s", listen)
	}

	idle := float64(DefaultIdleLockMinutes)
	if f.IdleLockMinutes != nil {
		idle = *f.IdleLockMinutes
	}
	if idle <= 0 || idle > 24*60 {
		return Config{}, fmt.Errorf("idleLockMinutes は 0 より大きく 1440 以下にしてください: %v", idle)
	}
	return Config{AppURL: u.String(), User: user, Listen: listen, IdleLockMinutes: idle}, nil
}

// Load は dir/config.json を読む。
func Load(dir string) (Config, error) {
	p := filepath.Join(dir, "config.json")
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("%w: %s を作ってください", ErrNotConfigured, p)
	}
	if err != nil {
		return Config{}, err
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return Config{}, fmt.Errorf("%s を読めません: %v", p, err)
	}
	return Resolve(f)
}

// IsLoopback は待ち受けがループバック（この PC の中だけ）か。
func (c Config) IsLoopback() bool {
	host, _, _ := net.SplitHostPort(c.Listen)
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
