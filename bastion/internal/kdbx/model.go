package kdbx

import (
	"bytes"
	"encoding/base64"
	"strings"
)

// Database は開いた保管庫。
type Database struct {
	Root       *Group
	recycleBin []byte
}

// Group はグループ（フォルダー）。
type Group struct {
	UUID    []byte
	Name    string
	Parent  *Group
	Entries []*Entry
	Groups  []*Group
}

// Field は文字列のフィールド。Protected はファイルの中で保護されていた（パスワードなど）か。
type Field struct {
	Value     string
	Protected bool
}

// Entry は項目。
type Entry struct {
	UUID        []byte
	Group       *Group
	Attachments []string
	fields      map[string]Field
	order       []string
}

// StandardFields は KeePass の標準のフィールド。
var StandardFields = []string{"Title", "UserName", "Password", "URL", "Notes"}

func isStandard(k string) bool {
	for _, s := range StandardFields {
		if s == k {
			return true
		}
	}
	return false
}

// ID は項目の UUID を URL に使える Base64url（パディングなし）にしたもの。
func (e *Entry) ID() string {
	return base64.RawURLEncoding.EncodeToString(e.UUID)
}

// Get はフィールドの値。無ければ空文字。
func (e *Entry) Get(name string) string {
	return e.fields[name].Value
}

// CustomFieldNames は標準以外のフィールドの名前（ファイルの中の順）。
func (e *Entry) CustomFieldNames() []string {
	var out []string
	for _, k := range e.order {
		if !isStandard(k) {
			out = append(out, k)
		}
	}
	return out
}

// GroupPath は最上位のグループからの道筋（最上位のグループ自体は含めない）。
func (e *Entry) GroupPath() string {
	var names []string
	for g := e.Group; g != nil && g.Parent != nil; g = g.Parent {
		names = append([]string{g.Name}, names...)
	}
	return strings.Join(names, " / ")
}

func (db *Database) inRecycleBin(e *Entry) bool {
	if len(db.recycleBin) == 0 {
		return false
	}
	for g := e.Group; g != nil; g = g.Parent {
		if bytes.Equal(g.UUID, db.recycleBin) {
			return true
		}
	}
	return false
}

// Entries はごみ箱を除くすべての項目（グループの中を深さ優先でたどる）。
func (db *Database) Entries() []*Entry {
	var out []*Entry
	var walk func(g *Group)
	walk = func(g *Group) {
		for _, e := range g.Entries {
			if !db.inRecycleBin(e) {
				out = append(out, e)
			}
		}
		for _, c := range g.Groups {
			walk(c)
		}
	}
	walk(db.Root)
	return out
}

// Find は ID で項目を探す（ごみ箱の項目は探さない）。
func (db *Database) Find(id string) *Entry {
	for _, e := range db.Entries() {
		if e.ID() == id {
			return e
		}
	}
	return nil
}
