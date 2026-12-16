// Package tokens は接続用トークンを管理する。
//
// nagi-cli・nagi-extension が nagi-bastion につなぐときに使う。ファイルにはトークンそのものではなく
// SHA-256 のハッシュだけを置く。トークンは作ったときに一度だけ表示する。
package tokens

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const prefix = "nbt_"

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Record はファイルに置く 1 件分。
type Record struct {
	Name      string `json:"name"`
	Hash      string `json:"hash"`
	CreatedAt string `json:"createdAt"`
}

// Store はトークンの一覧。
type Store struct {
	file    string
	mu      sync.RWMutex
	records []Record
}

type fileFormat struct {
	Tokens []Record `json:"tokens"`
}

// Load は file を読む。無ければ空の一覧にする。
func Load(file string) (*Store, error) {
	s := &Store{file: file}
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var f fileFormat
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s を読めません: %v", file, err)
	}
	for _, r := range f.Tokens {
		if r.Name != "" && hashPattern.MatchString(r.Hash) {
			s.records = append(s.records, r)
		}
	}
	return s, nil
}

// List はトークンの一覧（ハッシュを含む）。
func (s *Store) List() []Record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Record(nil), s.records...)
}

func hash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// Add はトークンを作って保存し、トークンそのものを返す（表示はこの一度だけ）。
func (s *Store) Add(name string) (string, error) {
	if !namePattern.MatchString(name) {
		return "", errors.New("名前は英小文字・数字・-・_ で 32 文字以内にしてください（例: cli, extension）")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.records {
		if r.Name == name {
			return "", fmt.Errorf("同じ名前のトークンがあります: %s", name)
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := prefix + base64.RawURLEncoding.EncodeToString(buf)
	s.records = append(s.records, Record{Name: name, Hash: hex.EncodeToString(hash(token)), CreatedAt: time.Now().UTC().Format(time.RFC3339)})
	if err := s.save(); err != nil {
		s.records = s.records[:len(s.records)-1]
		return "", err
	}
	return token, nil
}

// Remove は name のトークンを消す。無ければ false。
func (s *Store) Remove(name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept []Record
	for _, r := range s.records {
		if r.Name != name {
			kept = append(kept, r)
		}
	}
	if len(kept) == len(s.records) {
		return false, nil
	}
	s.records = kept
	return true, s.save()
}

// Verify は一致するトークンの名前を返す。一致しなければ空文字。
func (s *Store) Verify(token string) string {
	if !strings.HasPrefix(token, prefix) || len(token) > 200 {
		return ""
	}
	h := hash(token)
	s.mu.RLock()
	defer s.mu.RUnlock()
	found := ""
	// すべてと比べ、一致した位置で処理時間が変わらないようにする
	for _, r := range s.records {
		want, _ := hex.DecodeString(r.Hash)
		if subtle.ConstantTimeCompare(h, want) == 1 {
			found = r.Name
		}
	}
	return found
}

func (s *Store) save() error {
	if err := os.MkdirAll(filepath.Dir(s.file), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(fileFormat{Tokens: s.records}, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.file + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.file)
}
