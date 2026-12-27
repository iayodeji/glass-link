package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"math/rand"
	"testing"
)

// A stand-in for the viewer: does exactly what the web page does with each message.
type fakeViewer struct {
	store  map[uint16]*image.YCbCr
	screen []*image.YCbCr
}

func (f *fakeViewer) take(t *testing.T, b []byte) (fresh int) {
	u := func(i int) int { return int(binary.BigEndian.Uint16(b[i*2:])) }
	w, h, n, d := u(0), u(1), u(2), u(3)
	if total := (w + 31) / 32 * ((h + 31) / 32); len(f.screen) != total {
		f.screen = make([]*image.YCbCr, total)
	}
	if n > 0 {
		m, err := jpeg.Decode(bytes.NewReader(b[(4+n+2*d)*2:]))
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < n; i++ {
			f.store[uint16(u(4+i))] = m.(*image.YCbCr).SubImage(image.Rect(i%perRow*32, i/perRow*32, i%perRow*32+32, i/perRow*32+32)).(*image.YCbCr)
		}
	}
	for i := 0; i < d; i++ {
		s := f.store[uint16(u(4+n+2*i+1))]
		if s == nil {
			t.Fatal("told to draw a square the viewer never got")
		}
		f.screen[u(4+n+2*i)] = s
	}
	return n
}

// The viewer's screen must match the real one, whatever was skipped or forgotten along the way.
func TestViewerAlwaysEndsUpRight(t *testing.T) {
	r, tl, f := rand.New(rand.NewSource(1)), newTiles(), &fakeViewer{store: map[uint16]*image.YCbCr{}}
	for step := 0; step < 120; step++ {
		w, h := 1000, 610 // not a multiple of 32, on purpose
		if step > 80 {
			w, h = 1440, 800
		}
		m := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
		cols := (w + 31) / 32
		want := make([]byte, cols*((h+31)/32))
		for i := range want {
			want[i] = byte(16 + 4*r.Intn(50))
			if step%3 == 0 {
				want[i] = byte(16 + step)
			}
			eachRow(m, i%cols*32, i/cols*32, func(p int, row []byte) {
				for j := range row {
					row[j] = 128
					if p == 0 {
						row[j] = want[i]
					}
				}
			})
		}
		if b := tl.update(m); b != nil {
			f.take(t, b)
		}
		for i, s := range f.screen {
			if s == nil {
				t.Fatalf("step %d: square %d is empty", step, i)
			}
			if got := s.Y[0]; int(got)-int(want[i]) > 2 || int(want[i])-int(got) > 2 {
				t.Fatalf("step %d: square %d shows %d, should be %d", step, i, got, want[i])
			}
		}
		if tl.update(m) != nil {
			t.Fatal("sent something although nothing changed")
		}
	}
}

// Going back to a screen they have seen must cost no pictures, and old squares must make room for new ones.
func TestRemembersAndForgets(t *testing.T) {
	tl, f := newTiles(), &fakeViewer{store: map[uint16]*image.YCbCr{}}
	screen := func(seed int64) *image.YCbCr {
		r, m := rand.New(rand.NewSource(seed)), image.NewYCbCr(image.Rect(0, 0, 1440, 800), image.YCbCrSubsampleRatio420)
		for i := range m.Y {
			m.Y[i] = byte(r.Intn(256))
		}
		return m
	}
	a, b := screen(1), screen(2)
	f.take(t, tl.update(a))
	f.take(t, tl.update(b))
	if n := f.take(t, tl.update(a)); n != 0 {
		t.Fatalf("going back sent %d squares again", n)
	}
	for i := int64(3); i < 40; i++ { // far more than the viewer can keep
		f.take(t, tl.update(screen(i)))
	}
	if len(tl.slot) > maxSlots {
		t.Fatal("keeps more squares than the viewer has room for")
	}
	if n := f.take(t, tl.update(a)); n == 0 {
		t.Fatal("claims the viewer still has squares it was told to overwrite")
	}
}
