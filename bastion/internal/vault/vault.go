// Package vault は復号した保管庫の状態（解錠中・施錠中）と、自動ロックを扱う。
package vault

import (
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/perorin0418/nagi-vault/bastion/internal/kdbx"
)

// ErrLocked は施錠中に値を求められたときに返す。
var ErrLocked = errors.New("施錠中です")

// Summary は値を含まない項目の情報（一覧用）。
type Summary struct {
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Group           string   `json:"group"`
	UserName        string   `json:"userName"`
	URL             string   `json:"url"`
	FieldNames      []string `json:"fieldNames"`
	AttachmentNames []string `json:"attachmentNames"`
}

// Detail は値を含む項目の情報。
type Detail struct {
	Summary
	Password string            `json:"password"`
	Notes    string            `json:"notes"`
	Fields   map[string]string `json:"fields"`
}

// Filter は一覧の絞り込み。Q はタイトル・グループ・ユーザー名・URL の部分一致、URL はホストの一致。
type Filter struct {
	Q   string
	URL string
}

// Status は状態。
type Status struct {
	Locked          bool    `json:"locked"`
	Entries         *int    `json:"entries"`
	IdleLockMinutes float64 `json:"idleLockMinutes"`
	LockAt          *string `json:"lockAt"`
}

// State は復号した保管庫を持つ。
type State struct {
	mu     sync.Mutex
	db     *kdbx.Database
	timer  *time.Timer
	lockAt time.Time
	idle   time.Duration
	idleM  float64
	onLock func(reason string)
}

// New は施錠した状態で作る。onLock は施錠したときに呼ばれる（解錠中から施錠したときだけ）。
func New(idleLockMinutes float64, onLock func(reason string)) *State {
	if onLock == nil {
		onLock = func(string) {}
	}
	return &State{idle: time.Duration(idleLockMinutes * float64(time.Minute)), idleM: idleLockMinutes, onLock: onLock}
}

// Unlock は復号した保管庫を持たせ、自動ロックの時計を始める。
func (s *State) Unlock(db *kdbx.Database) {
	s.mu.Lock()
	s.db = db
	s.touchLocked()
	s.mu.Unlock()
}

// Locked は施錠中か。
func (s *State) Locked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db == nil
}

// Touch は使われたことを知らせる（自動ロックまでの時間を延ばす）。
func (s *State) Touch() {
	s.mu.Lock()
	s.touchLocked()
	s.mu.Unlock()
}

func (s *State) touchLocked() {
	if s.db == nil {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.lockAt = time.Now().Add(s.idle)
	db := s.db
	s.timer = time.AfterFunc(s.idle, func() { s.lockIf(db, "idle") })
}

// Lock はすぐに施錠する。
func (s *State) Lock(reason string) {
	s.lockIf(nil, reason)
}

// lockIf は、only が nil か、今の保管庫が only のときだけ施錠する（古いタイマーで新しい解錠を消さないため）。
func (s *State) lockIf(only *kdbx.Database, reason string) {
	s.mu.Lock()
	if s.db == nil || (only != nil && s.db != only) {
		s.mu.Unlock()
		return
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	// 参照を外して、ガベージコレクションに任せる（Go の文字列はメモリを確実に消す手段が無い）
	s.db = nil
	s.lockAt = time.Time{}
	s.mu.Unlock()
	s.onLock(reason)
}

func summary(e *kdbx.Entry) Summary {
	return Summary{
		ID:              e.ID(),
		Title:           e.Get("Title"),
		Group:           e.GroupPath(),
		UserName:        e.Get("UserName"),
		URL:             e.Get("URL"),
		FieldNames:      nonNil(e.CustomFieldNames()),
		AttachmentNames: nonNil(e.Attachments),
	}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func hostOf(raw string) string {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// URLMatches は、項目の URL のホストが、対象のホストと同じか、その上位のドメインか。
func URLMatches(entryURL, target string) bool {
	a, b := hostOf(entryURL), hostOf(target)
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasSuffix(b, "."+a)
}

// List は値を含まない一覧。
func (s *State) List(f Filter) ([]Summary, error) {
	s.mu.Lock()
	db := s.db
	s.mu.Unlock()
	if db == nil {
		return nil, ErrLocked
	}
	q := strings.ToLower(f.Q)
	out := []Summary{}
	for _, e := range db.Entries() {
		sm := summary(e)
		if q != "" {
			hit := false
			for _, v := range []string{sm.Title, sm.Group, sm.UserName, sm.URL} {
				if strings.Contains(strings.ToLower(v), q) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		if f.URL != "" && !URLMatches(sm.URL, f.URL) {
			continue
		}
		out = append(out, sm)
	}
	return out, nil
}

// Get は ID の項目の値。無ければ nil。
func (s *State) Get(id string) (*Detail, error) {
	s.mu.Lock()
	db := s.db
	s.mu.Unlock()
	if db == nil {
		return nil, ErrLocked
	}
	e := db.Find(id)
	if e == nil {
		return nil, nil
	}
	d := &Detail{Summary: summary(e), Password: e.Get("Password"), Notes: e.Get("Notes"), Fields: map[string]string{}}
	for _, k := range e.CustomFieldNames() {
		d.Fields[k] = e.Get(k)
	}
	return d, nil
}

// Status は状態。
func (s *State) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Locked: s.db == nil, IdleLockMinutes: s.idleM}
	if s.db != nil {
		n := len(s.db.Entries())
		st.Entries = &n
		t := s.lockAt.UTC().Format(time.RFC3339)
		st.LockAt = &t
	}
	return st
}
