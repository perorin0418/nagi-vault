package kdbx

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/xml"
	"io"
	"strings"

	"golang.org/x/crypto/chacha20"
	"golang.org/x/crypto/salsa20/salsa"
)

const (
	streamSalsa20  = 2
	streamChaCha20 = 3
)

// keyStream は保護された値（Protected="True"）の XOR に使う、内側の暗号の鍵の流れ。
// 値はファイルの中に出てくる順（履歴の中の値も含む）に、続けて復号しなければならない。
type keyStream interface {
	XORKeyStream(dst, src []byte)
}

// salsa20Stream は KeePass の Salsa20（固定の nonce、鍵は SHA-256）。
type salsa20Stream struct {
	key     [32]byte
	nonce   [16]byte // 8 バイトの nonce と 8 バイトのカウンター
	buf     [64]byte
	bufUsed int
}

func (s *salsa20Stream) XORKeyStream(dst, src []byte) {
	for i := range src {
		if s.bufUsed == len(s.buf) {
			var zero [64]byte
			salsa.XORKeyStream(s.buf[:], zero[:], &s.nonce, &s.key)
			for j := 8; j < 16; j++ { // カウンターを 1 進める
				s.nonce[j]++
				if s.nonce[j] != 0 {
					break
				}
			}
			s.bufUsed = 0
		}
		dst[i] = src[i] ^ s.buf[s.bufUsed]
		s.bufUsed++
	}
}

func newInnerStream(id uint32, key []byte) (keyStream, error) {
	switch id {
	case streamChaCha20:
		h := sha512.Sum512(key)
		return chacha20.NewUnauthenticatedCipher(h[:32], h[32:44])
	case streamSalsa20:
		s := &salsa20Stream{key: sha256.Sum256(key), bufUsed: 64}
		copy(s.nonce[:8], []byte{0xE8, 0x30, 0x09, 0x4B, 0x97, 0x20, 0x5D, 0x2A})
		return s, nil
	default:
		return nil, unsupported("内側の暗号の種類 %d", id)
	}
}

// node は XML の要素。保護された値は、読みながら復号して Text に入れる。
type node struct {
	name     string
	attrs    map[string]string
	text     strings.Builder
	children []*node
}

func (n *node) child(name string) *node {
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

func (n *node) childText(name string) string {
	if c := n.child(name); c != nil {
		return c.text.String()
	}
	return ""
}

func parseXML(b []byte, stream keyStream) (*Database, error) {
	dec := xml.NewDecoder(bytes.NewReader(b))
	var stack []*node
	var root *node
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, corrupt("XML を読めません: %v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &node{name: t.Name.Local}
			for _, a := range t.Attr {
				if n.attrs == nil {
					n.attrs = map[string]string{}
				}
				n.attrs[a.Name.Local] = a.Value
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			} else if root == nil {
				root = n
			}
			stack = append(stack, n)
			if len(stack) > 256 {
				return nil, corrupt("XML の入れ子が深すぎます")
			}
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(t)
			}
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, corrupt("XML の終わりが合いません")
			}
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if strings.EqualFold(n.attrs["Protected"], "True") {
				raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(n.text.String()))
				if err != nil {
					return nil, corrupt("保護された値を読めません")
				}
				stream.XORKeyStream(raw, raw)
				n.text.Reset()
				n.text.Write(raw)
				n.attrs["Protected"] = "decrypted"
			}
		}
	}
	if root == nil || root.name != "KeePassFile" {
		return nil, corrupt("KeePassFile がありません")
	}
	return buildDatabase(root)
}

func decodeUUID(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != 16 {
		return nil
	}
	return b
}

func buildDatabase(root *node) (*Database, error) {
	db := &Database{}
	if meta := root.child("Meta"); meta != nil {
		db.recycleBin = decodeUUID(meta.childText("RecycleBinUUID"))
	}
	r := root.child("Root")
	if r == nil {
		return nil, corrupt("Root がありません")
	}
	g := r.child("Group")
	if g == nil {
		return nil, corrupt("最上位のグループがありません")
	}
	db.Root = buildGroup(g, nil)
	return db, nil
}

func buildGroup(n *node, parent *Group) *Group {
	g := &Group{UUID: decodeUUID(n.childText("UUID")), Name: n.childText("Name"), Parent: parent}
	for _, c := range n.children {
		switch c.name {
		case "Entry":
			g.Entries = append(g.Entries, buildEntry(c, g))
		case "Group":
			g.Groups = append(g.Groups, buildGroup(c, g))
		}
	}
	return g
}

func buildEntry(n *node, parent *Group) *Entry {
	e := &Entry{UUID: decodeUUID(n.childText("UUID")), Group: parent, fields: map[string]Field{}}
	for _, c := range n.children {
		switch c.name {
		case "String":
			k := c.childText("Key")
			v := c.child("Value")
			if k == "" || v == nil {
				continue
			}
			if _, dup := e.fields[k]; !dup {
				e.order = append(e.order, k)
			}
			e.fields[k] = Field{Value: v.text.String(), Protected: v.attrs["Protected"] == "decrypted"}
		case "Binary":
			if k := c.childText("Key"); k != "" {
				e.Attachments = append(e.Attachments, k)
			}
		}
		// History（過去の版）は値を読み進めるためだけに解析し、項目としては扱わない
	}
	return e
}
