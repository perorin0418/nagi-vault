// Package kdbx は KeePass の保管庫ファイル（KDBX 4）を読む。書き込みはしない。
//
// Go の代表的なライブラリ（gokeepasslib v3.7.1）は、nagi-vault の画面が使う Argon2id に対応していないため、
// 読み込みだけを自前で実装する。対応するのは次の組み合わせ。
//   - 鍵導出: Argon2id・Argon2d・AES-KDF
//   - 暗号: AES-256-CBC・ChaCha20
//   - 内側の暗号（保護された値）: ChaCha20・Salsa20
//
// 形式の出典: KeePass の KDBX 4 の仕様（https://keepass.info/help/kb/kdbx_4.html）と、
// nagi-vault の画面が使う kdbxweb の実装。
package kdbx

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/tobischo/argon2"
	xargon2 "golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20"
)

var (
	// ErrWrongPassword はマスターパスワードが違うとき（ヘッダーの HMAC が合わないとき）に返す。
	ErrWrongPassword = errors.New("マスターパスワードが違います")
	// ErrUnsupported は対応していない形式・暗号のときに返す。
	ErrUnsupported = errors.New("対応していない保管庫の形式です")
	// ErrCorrupt はファイルが壊れているときに返す。
	ErrCorrupt = errors.New("保管庫のファイルが壊れています")
)

const (
	sig1 = 0x9AA2D903
	sig2 = 0xB54BFB67

	hEnd           = 0
	hCipherID      = 2
	hCompression   = 3
	hMasterSeed    = 4
	hEncryptionIV  = 7
	hKdfParameters = 11

	innerEnd       = 0
	innerStreamID  = 1
	innerStreamKey = 2
	innerBinary    = 3

	// 展開後の大きさの上限（nagi-vault の保管庫の上限 64 MiB に余裕を持たせる）
	maxPlainBytes = 512 << 20
	// 鍵導出の設定値の上限（壊れた・悪意のあるファイルでメモリや時間を使い果たさないため）
	maxArgonMemoryBytes = 4 << 30
	maxArgonIterations  = 1 << 20
	maxAesRounds        = 1 << 32
)

var (
	cipherAES      = []byte{0x31, 0xC1, 0xF2, 0xE6, 0xBF, 0x71, 0x43, 0x50, 0xBE, 0x58, 0x05, 0x21, 0x6A, 0xFC, 0x5A, 0xFF}
	cipherChaCha20 = []byte{0xD6, 0x03, 0x8A, 0x2B, 0x8B, 0x6F, 0x4C, 0xB5, 0xA5, 0x24, 0x33, 0x9A, 0x31, 0xDB, 0xB5, 0x9A}
	kdfAES         = []byte{0xC9, 0xD9, 0xF3, 0x9A, 0x62, 0x8A, 0x44, 0x60, 0xBF, 0x74, 0x0D, 0x08, 0xC1, 0x8A, 0x4F, 0xEA}
	kdfArgon2d     = []byte{0xEF, 0x63, 0x6D, 0xDF, 0x8C, 0x29, 0x44, 0x4B, 0x91, 0xF7, 0xA9, 0xA4, 0x03, 0xE3, 0x0A, 0x0C}
	kdfArgon2id    = []byte{0x9E, 0x29, 0x8B, 0x19, 0x56, 0xDB, 0x47, 0x73, 0xB2, 0x3D, 0xFC, 0x3E, 0xC6, 0xF0, 0xA1, 0xE6}
)

func corrupt(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrCorrupt, fmt.Sprintf(format, a...))
}

func unsupported(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsupported, fmt.Sprintf(format, a...))
}

type header struct {
	raw         []byte
	cipherID    []byte
	compressed  bool
	masterSeed  []byte
	iv          []byte
	kdfParams   map[string]any
	headerBytes int
}

// reader は範囲の確認つきでバイト列を読む。
type reader struct {
	b   []byte
	pos int
}

func (r *reader) take(n int) ([]byte, error) {
	if n < 0 || r.pos+n > len(r.b) || r.pos+n < r.pos {
		return nil, corrupt("ファイルが途中で終わっています")
	}
	out := r.b[r.pos : r.pos+n]
	r.pos += n
	return out, nil
}

func (r *reader) u8() (byte, error) {
	b, err := r.take(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

func (r *reader) u16() (uint16, error) {
	b, err := r.take(2)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(b), nil
}

func (r *reader) u32() (uint32, error) {
	b, err := r.take(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}

func parseHeader(data []byte) (*header, error) {
	r := &reader{b: data}
	s1, err := r.u32()
	if err != nil {
		return nil, err
	}
	s2, err := r.u32()
	if err != nil {
		return nil, err
	}
	if s1 != sig1 || s2 != sig2 {
		return nil, unsupported("KeePass の保管庫ではありません")
	}
	if _, err := r.u16(); err != nil { // 小さい版番号
		return nil, err
	}
	major, err := r.u16()
	if err != nil {
		return nil, err
	}
	if major != 4 {
		return nil, unsupported("KDBX %d 形式には対応していません（KDBX 4 だけ）", major)
	}

	h := &header{}
	for {
		id, err := r.u8()
		if err != nil {
			return nil, err
		}
		size, err := r.u32()
		if err != nil {
			return nil, err
		}
		if size > 1<<20 {
			return nil, corrupt("ヘッダーの項目が大きすぎます")
		}
		v, err := r.take(int(size))
		if err != nil {
			return nil, err
		}
		switch id {
		case hEnd:
			h.headerBytes = r.pos
			h.raw = data[:r.pos]
			if h.cipherID == nil || h.masterSeed == nil || h.iv == nil || h.kdfParams == nil {
				return nil, corrupt("ヘッダーに必要な項目がありません")
			}
			return h, nil
		case hCipherID:
			h.cipherID = v
		case hCompression:
			if len(v) != 4 {
				return nil, corrupt("圧縮の指定が不正です")
			}
			switch binary.LittleEndian.Uint32(v) {
			case 0:
			case 1:
				h.compressed = true
			default:
				return nil, unsupported("圧縮の方式")
			}
		case hMasterSeed:
			if len(v) != 32 {
				return nil, corrupt("マスターシードの長さが不正です")
			}
			h.masterSeed = v
		case hEncryptionIV:
			h.iv = v
		case hKdfParameters:
			p, err := parseVariantDictionary(v)
			if err != nil {
				return nil, err
			}
			h.kdfParams = p
		}
	}
}

// parseVariantDictionary は KDBX 4 の VariantDictionary（鍵導出の設定値など）を読む。
func parseVariantDictionary(b []byte) (map[string]any, error) {
	r := &reader{b: b}
	ver, err := r.u16()
	if err != nil {
		return nil, err
	}
	if ver>>8 != 1 {
		return nil, unsupported("VariantDictionary の版 %#x", ver)
	}
	out := map[string]any{}
	for {
		typ, err := r.u8()
		if err != nil {
			return nil, err
		}
		if typ == 0 {
			return out, nil
		}
		kl, err := r.u32()
		if err != nil {
			return nil, err
		}
		k, err := r.take(int(kl))
		if err != nil {
			return nil, err
		}
		vl, err := r.u32()
		if err != nil {
			return nil, err
		}
		v, err := r.take(int(vl))
		if err != nil {
			return nil, err
		}
		switch typ {
		case 0x04: // UInt32
			if len(v) != 4 {
				return nil, corrupt("UInt32 の長さ")
			}
			out[string(k)] = uint64(binary.LittleEndian.Uint32(v))
		case 0x05: // UInt64
			if len(v) != 8 {
				return nil, corrupt("UInt64 の長さ")
			}
			out[string(k)] = binary.LittleEndian.Uint64(v)
		case 0x08: // Bool
			out[string(k)] = len(v) == 1 && v[0] != 0
		case 0x0C, 0x0D: // Int32・Int64（鍵導出では使わない）
			out[string(k)] = nil
		case 0x18: // String
			out[string(k)] = string(v)
		case 0x42: // ByteArray
			out[string(k)] = v
		default:
			return nil, unsupported("VariantDictionary の型 %#x", typ)
		}
	}
}

func paramBytes(p map[string]any, k string) ([]byte, bool) {
	v, ok := p[k].([]byte)
	return v, ok
}

func paramUint(p map[string]any, k string) (uint64, bool) {
	v, ok := p[k].(uint64)
	return v, ok
}

// transformKey は合成鍵から鍵導出関数で変換後の鍵を作る。
func transformKey(composite []byte, p map[string]any) ([]byte, error) {
	uuid, ok := paramBytes(p, "$UUID")
	if !ok {
		return nil, corrupt("鍵導出の種類がありません")
	}
	switch {
	case bytes.Equal(uuid, kdfArgon2id), bytes.Equal(uuid, kdfArgon2d):
		salt, ok1 := paramBytes(p, "S")
		par, ok2 := paramUint(p, "P")
		mem, ok3 := paramUint(p, "M")
		it, ok4 := paramUint(p, "I")
		ver, ok5 := paramUint(p, "V")
		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
			return nil, corrupt("Argon2 の設定値が足りません")
		}
		if ver != 0x13 {
			return nil, unsupported("Argon2 の版 %#x", ver)
		}
		if k, ok := paramBytes(p, "K"); ok && len(k) > 0 {
			return nil, unsupported("Argon2 の秘密の値（K）")
		}
		if a, ok := paramBytes(p, "A"); ok && len(a) > 0 {
			return nil, unsupported("Argon2 の付加データ（A）")
		}
		if par < 1 || par > math.MaxUint8 || it < 1 || it > maxArgonIterations || mem < 8*1024 || mem > maxArgonMemoryBytes {
			return nil, corrupt("Argon2 の設定値が範囲外です（並列 %d、回数 %d、メモリ %d バイト）", par, it, mem)
		}
		kib := uint32(mem / 1024)
		if bytes.Equal(uuid, kdfArgon2id) {
			return xargon2.IDKey(composite, salt, uint32(it), kib, uint8(par), 32), nil
		}
		return argon2.DKey(composite, salt, uint32(it), kib, uint8(par), 32), nil
	case bytes.Equal(uuid, kdfAES):
		seed, ok1 := paramBytes(p, "S")
		rounds, ok2 := paramUint(p, "R")
		if !ok1 || !ok2 || len(seed) != 32 {
			return nil, corrupt("AES-KDF の設定値が不正です")
		}
		if rounds > maxAesRounds {
			return nil, corrupt("AES-KDF の回数が範囲外です")
		}
		block, err := aes.NewCipher(seed)
		if err != nil {
			return nil, err
		}
		k := append([]byte(nil), composite...)
		for i := uint64(0); i < rounds; i++ {
			block.Encrypt(k[:16], k[:16])
			block.Encrypt(k[16:], k[16:])
		}
		sum := sha256.Sum256(k)
		return sum[:], nil
	default:
		return nil, unsupported("鍵導出の種類")
	}
}

func u64le(v uint64) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, v)
	return b
}

func blockHMACKey(base []byte, index uint64) []byte {
	h := sha512.New()
	h.Write(u64le(index))
	h.Write(base)
	return h.Sum(nil)
}

// readBlocks は HMAC で守られたブロックの列を確かめながらつなぐ。
func readBlocks(data []byte, hmacBase []byte) ([]byte, error) {
	r := &reader{b: data}
	var out bytes.Buffer
	for index := uint64(0); ; index++ {
		mac, err := r.take(32)
		if err != nil {
			return nil, err
		}
		size, err := r.u32()
		if err != nil {
			return nil, err
		}
		if size > maxPlainBytes || out.Len()+int(size) > maxPlainBytes {
			return nil, corrupt("ブロックが大きすぎます")
		}
		block, err := r.take(int(size))
		if err != nil {
			return nil, err
		}
		m := hmac.New(sha256.New, blockHMACKey(hmacBase, index))
		m.Write(u64le(index))
		sb := make([]byte, 4)
		binary.LittleEndian.PutUint32(sb, size)
		m.Write(sb)
		m.Write(block)
		if !hmac.Equal(m.Sum(nil), mac) {
			return nil, corrupt("ブロック %d の HMAC が合いません", index)
		}
		if size == 0 {
			return out.Bytes(), nil
		}
		out.Write(block)
	}
}

func decrypt(h *header, key, data []byte) ([]byte, error) {
	switch {
	case bytes.Equal(h.cipherID, cipherAES):
		if len(h.iv) != aes.BlockSize || len(data) == 0 || len(data)%aes.BlockSize != 0 {
			return nil, corrupt("AES の暗号文の長さが不正です")
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		out := make([]byte, len(data))
		cipher.NewCBCDecrypter(block, h.iv).CryptBlocks(out, data)
		pad := int(out[len(out)-1])
		if pad < 1 || pad > aes.BlockSize {
			return nil, corrupt("AES のパディングが不正です")
		}
		for _, b := range out[len(out)-pad:] {
			if int(b) != pad {
				return nil, corrupt("AES のパディングが不正です")
			}
		}
		return out[:len(out)-pad], nil
	case bytes.Equal(h.cipherID, cipherChaCha20):
		if len(h.iv) != chacha20.NonceSize {
			return nil, corrupt("ChaCha20 の IV の長さが不正です")
		}
		c, err := chacha20.NewUnauthenticatedCipher(key, h.iv)
		if err != nil {
			return nil, err
		}
		out := make([]byte, len(data))
		c.XORKeyStream(out, data)
		return out, nil
	default:
		return nil, unsupported("暗号の種類（AES と ChaCha20 だけに対応）")
	}
}

// Open はマスターパスワードで保管庫を開く。
func Open(data []byte, password string) (*Database, error) {
	h, err := parseHeader(data)
	if err != nil {
		return nil, err
	}
	r := &reader{b: data, pos: h.headerBytes}
	sum, err := r.take(32)
	if err != nil {
		return nil, err
	}
	if got := sha256.Sum256(h.raw); !hmac.Equal(got[:], sum) {
		return nil, corrupt("ヘッダーのハッシュが合いません")
	}
	headerMAC, err := r.take(32)
	if err != nil {
		return nil, err
	}

	pw := sha256.Sum256([]byte(password))
	composite := sha256.Sum256(pw[:])
	transformed, err := transformKey(composite[:], h.kdfParams)
	if err != nil {
		return nil, err
	}
	encKey := sha256.Sum256(append(append([]byte(nil), h.masterSeed...), transformed...))
	baseHash := sha512.New()
	baseHash.Write(h.masterSeed)
	baseHash.Write(transformed)
	baseHash.Write([]byte{1})
	hmacBase := baseHash.Sum(nil)

	m := hmac.New(sha256.New, blockHMACKey(hmacBase, math.MaxUint64))
	m.Write(h.raw)
	if !hmac.Equal(m.Sum(nil), headerMAC) {
		return nil, ErrWrongPassword
	}

	enc, err := readBlocks(data[r.pos:], hmacBase)
	if err != nil {
		return nil, err
	}
	plain, err := decrypt(h, encKey[:], enc)
	if err != nil {
		return nil, err
	}
	if h.compressed {
		zr, err := gzip.NewReader(bytes.NewReader(plain))
		if err != nil {
			return nil, corrupt("展開できません: %v", err)
		}
		plain, err = io.ReadAll(io.LimitReader(zr, maxPlainBytes+1))
		if err != nil {
			return nil, corrupt("展開できません: %v", err)
		}
		if len(plain) > maxPlainBytes {
			return nil, corrupt("展開後が大きすぎます")
		}
	}
	return parseInner(plain)
}

func parseInner(plain []byte) (*Database, error) {
	r := &reader{b: plain}
	var streamID uint32
	var streamKey []byte
	for {
		id, err := r.u8()
		if err != nil {
			return nil, err
		}
		size, err := r.u32()
		if err != nil {
			return nil, err
		}
		v, err := r.take(int(size))
		if err != nil {
			return nil, err
		}
		if id == innerEnd {
			break
		}
		switch id {
		case innerStreamID:
			if len(v) != 4 {
				return nil, corrupt("内側の暗号の指定が不正です")
			}
			streamID = binary.LittleEndian.Uint32(v)
		case innerStreamKey:
			streamKey = v
		case innerBinary:
			// 添付ファイルの中身。nagi-bastion は名前だけを扱うので読み飛ばす
		}
	}
	stream, err := newInnerStream(streamID, streamKey)
	if err != nil {
		return nil, err
	}
	return parseXML(plain[r.pos:], stream)
}
