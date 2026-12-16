// Package audit は取り出しの記録を書く。
//
// いつ・どのトークンで・どこから・どの項目を取り出したかを JSON Lines で書く。
// 値（パスワードなど）は書かない。書いてよいのは、項目の ID とタイトルまで。
package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Record は 1 件分。値は文字列・数値・真偽値・nil にする。
type Record map[string]any

// Logger は記録を受け取る。
type Logger func(Record)

// File は file に追記する Logger を返す。echo には書いた記録を渡す（端末・通知への表示用）。
func File(file string, echo func(Record)) (Logger, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	var mu sync.Mutex
	return func(r Record) {
		out := Record{"ts": time.Now().UTC().Format(time.RFC3339Nano)}
		for k, v := range r {
			out[k] = v
		}
		b, err := json.Marshal(out)
		if err == nil {
			mu.Lock()
			if f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				_, _ = f.Write(append(b, '\n'))
				_ = f.Close()
			}
			mu.Unlock()
		}
		if echo != nil {
			echo(out)
		}
	}, nil
}
