package main

import (
	"bytes"
	"encoding/binary"
	"hash/maphash"
	"image"
	"image/jpeg"
)

// React for pixels. The screen is cut into squares and each square is sent whole, never as "change this a bit".
// So nothing depends on an earlier piece, and a slow viewer can skip straight to the newest screen.
const (
	tile     = 32
	perRow   = 32   // squares per row in the picture we send
	maxSlots = 8192 // squares the viewer keeps (a 4096 x 2048 canvas)
	quality  = 90
)

// Tiles knows what one viewer has: what is on their screen, and which squares they remember.
type Tiles struct {
	w, h   int
	screen []uint64          // position: what is drawn there
	slot   map[uint64]uint16 // square: where the viewer keeps it
	owner  [maxSlots]uint64  // slot: which square is in it
	used   [maxSlots]uint32  // slot: when it was last needed
	hand   int
	clock  uint32
	seed   maphash.Seed
}

func newTiles() *Tiles { return &Tiles{slot: map[uint64]uint16{}, seed: maphash.MakeSeed()} }

// area copies one square out of (or into) the three colour planes, row by row.
func eachRow(m *image.YCbCr, x, y int, f func(plane int, row []byte)) {
	w, h := min(tile, m.Rect.Dx()-x), min(tile, m.Rect.Dy()-y)
	for r := 0; r < h; r++ {
		o := m.YOffset(m.Rect.Min.X+x, m.Rect.Min.Y+y+r)
		f(0, m.Y[o:o+w])
	}
	sx, sy := scale(m)
	for r := 0; r < (h+sy-1)/sy; r++ {
		o := m.COffset(m.Rect.Min.X+x, m.Rect.Min.Y+y+r*sy)
		f(1, m.Cb[o:o+(w+sx-1)/sx])
		f(2, m.Cr[o:o+(w+sx-1)/sx])
	}
}

func scale(m *image.YCbCr) (int, int) {
	switch m.SubsampleRatio {
	case image.YCbCrSubsampleRatio422:
		return 2, 1
	case image.YCbCrSubsampleRatio420:
		return 2, 2
	case image.YCbCrSubsampleRatio440:
		return 1, 2
	}
	return 1, 1
}

func (t *Tiles) hash(m *image.YCbCr, x, y int) uint64 {
	var h maphash.Hash
	h.SetSeed(t.seed)
	eachRow(m, x, y, func(_ int, row []byte) { h.Write(row) })
	return h.Sum64() | 1 // 0 means "nothing here yet"
}

// place finds a slot for a new square, reusing one that has not been needed for a while.
func (t *Tiles) place(k uint64) uint16 {
	for pass := 0; ; pass++ {
		t.hand = (t.hand + 1) % maxSlots
		if age := t.clock - t.used[t.hand]; t.owner[t.hand] != 0 && (age == 0 || age < 200 && pass < maxSlots) {
			continue
		}
		delete(t.slot, t.owner[t.hand])
		t.owner[t.hand], t.slot[k] = k, uint16(t.hand)
		return uint16(t.hand)
	}
}

// update compares the newest screen with what this viewer has, and returns only what they are missing.
// Layout: width, height, new squares, drawn squares; a slot for each new one; position and slot for each drawn one; then one JPEG holding the new ones.
func (t *Tiles) update(m *image.YCbCr) []byte {
	w, h := m.Rect.Dx(), m.Rect.Dy()
	if w != t.w || h != t.h {
		t.w, t.h = w, h
		t.screen = make([]uint64, ((w+tile-1)/tile)*((h+tile-1)/tile))
	}
	t.clock++
	type at struct{ x, y int }
	var fresh []at
	var slots, draws []uint16
	cols := (w + tile - 1) / tile
	for i := range t.screen {
		x, y := i%cols*tile, i/cols*tile
		k := t.hash(m, x, y)
		s, known := t.slot[k]
		if known {
			t.used[s] = t.clock
		}
		if t.screen[i] == k {
			continue
		}
		if !known {
			s = t.place(k)
			t.used[s] = t.clock
			fresh, slots = append(fresh, at{x, y}), append(slots, s)
		}
		t.screen[i] = k
		draws = append(draws, uint16(i), s)
	}
	if len(draws) == 0 {
		return nil
	}
	var b bytes.Buffer
	for _, v := range []int{w, h, len(fresh), len(draws) / 2} {
		binary.Write(&b, binary.BigEndian, uint16(v))
	}
	binary.Write(&b, binary.BigEndian, slots)
	binary.Write(&b, binary.BigEndian, draws)
	if n := len(fresh); n > 0 {
		sheet := image.NewYCbCr(image.Rect(0, 0, min(n, perRow)*tile, (n+perRow-1)/perRow*tile), m.SubsampleRatio)
		for i, p := range fresh {
			var rows [][]byte
			eachRow(m, p.x, p.y, func(_ int, row []byte) { rows = append(rows, row) })
			j := 0
			// A square cut off by the screen edge has fewer rows; walk both by plane.
			dst := sheet.SubImage(image.Rect(i%perRow*tile, i/perRow*tile, i%perRow*tile+min(tile, w-p.x), i/perRow*tile+min(tile, h-p.y))).(*image.YCbCr)
			eachRow(dst, 0, 0, func(_ int, row []byte) { copy(row, rows[j]); j++ })
		}
		jpeg.Encode(&b, sheet, &jpeg.Options{Quality: quality})
	}
	return b.Bytes()
}
