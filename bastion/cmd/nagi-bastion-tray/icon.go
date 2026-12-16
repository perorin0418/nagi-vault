package main

import (
	"bytes"
	"encoding/binary"
)

// タスクトレイのアイコン（16×16 の ICO）。画像ファイルを置かず、ここで描く。
// 施錠中は灰色、解錠中は橙色の鍵穴の形にする。
var (
	iconLocked   = makeIcon(0x80, 0x80, 0x80)
	iconUnlocked = makeIcon(0xE0, 0x80, 0x20)
)

// keyhole は 16×16 の形（# が色を塗る点）。
var keyhole = [16]string{
	"................",
	"....########....",
	"...##########...",
	"..############..",
	"..#####..#####..",
	"..####....####..",
	"..####....####..",
	"..#####..#####..",
	"..######..####..",
	"..######..####..",
	"..######..####..",
	"..#####....###..",
	"..############..",
	"...##########...",
	"....########....",
	"................",
}

func makeIcon(r, g, b byte) []byte {
	const size = 16
	var px bytes.Buffer
	// BMP は下の行から書く。色は BGRA
	for y := size - 1; y >= 0; y-- {
		for x := 0; x < size; x++ {
			if keyhole[y][x] == '#' {
				px.Write([]byte{b, g, r, 0xFF})
			} else {
				px.Write([]byte{0, 0, 0, 0})
			}
		}
	}
	mask := make([]byte, size*4) // AND マスク（1 行 4 バイト。透明度は上の色の A で決まる）

	var img bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&img, le, uint32(40))    // BITMAPINFOHEADER の大きさ
	_ = binary.Write(&img, le, int32(size))   // 幅
	_ = binary.Write(&img, le, int32(size*2)) // 高さ（色と AND マスクの 2 枚分）
	_ = binary.Write(&img, le, uint16(1))     // 面の数
	_ = binary.Write(&img, le, uint16(32))    // 1 点のビット数
	_ = binary.Write(&img, le, uint32(0))     // 圧縮なし
	_ = binary.Write(&img, le, uint32(px.Len()+len(mask)))
	_ = binary.Write(&img, le, [4]uint32{}) // 解像度・色の数
	img.Write(px.Bytes())
	img.Write(mask)

	var ico bytes.Buffer
	_ = binary.Write(&ico, le, [3]uint16{0, 1, 1}) // 予約・種類（アイコン）・枚数
	ico.Write([]byte{size, size, 0, 0})            // 幅・高さ・色の数・予約
	_ = binary.Write(&ico, le, uint16(1))          // 面の数
	_ = binary.Write(&ico, le, uint16(32))         // 1 点のビット数
	_ = binary.Write(&ico, le, uint32(img.Len()))
	_ = binary.Write(&ico, le, uint32(6+16)) // 画像の位置
	ico.Write(img.Bytes())
	return ico.Bytes()
}
