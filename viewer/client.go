package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Key is this device's key for one link. Only the public half can be read.
type Key interface {
	Public() string
	Sign(text string) (string, error)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Client speaks to one private link.
type Client struct {
	base, origin string
	web          *http.Client
	mu           sync.Mutex
	pass         string
}

type hello struct {
	ID, Nonce, Work, Terms string
	Claimed                bool
	Error                  string
}

func newClient(link string) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Host == "" || !strings.HasPrefix(u.Path, "/s/") {
		return nil, errors.New("That does not look like a preview link.")
	}
	if h := u.Hostname(); u.Scheme != "https" && h != "127.0.0.1" && h != "localhost" {
		return nil, errors.New("This link is not secure, so it was not opened.")
	}
	return &Client{base: u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), origin: u.Scheme + "://" + u.Host, web: &http.Client{}}, nil
}

func (c *Client) ask(ctx context.Context, method, path string, body any) (*http.Response, error) {
	raw, _ := json.Marshal(body)
	r, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", c.origin)
	r.Header.Set("X-Glass-App", "1")
	c.mu.Lock()
	r.Header.Set("X-Pass", c.pass)
	c.mu.Unlock()
	return c.web.Do(r)
}

func (c *Client) json(method, path string, body, out any) error {
	ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	r, err := c.ask(ctx, method, path, body)
	if err != nil {
		return errors.New("Could not reach the preview. Check your connection.")
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	if r.StatusCode != 200 {
		var e struct{ Error string }
		json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = "Something went wrong."
		}
		return errors.New(e.Error)
	}
	return json.Unmarshal(raw, out)
}

func (c *Client) hello() (h hello, err error) { err = c.json("GET", "/hello", nil, &h); return }

// enter uses the code once and signs the terms, naming the exact work and that the app was used.
func (c *Client) enter(k Key, email, code string) error {
	h, err := c.hello()
	if err != nil {
		return err
	}
	email = strings.ToLower(strings.TrimSpace(email))
	sig, err := k.Sign("glass-link v1 accept\nterms: " + h.Terms + "\nlink: " + h.ID + "\nwork: " + h.Work + "\nemail: " + email + "\nviewer: app\nnonce: " + h.Nonce)
	if err != nil {
		return err
	}
	return c.json("POST", "/enter", map[string]any{"email": email, "code": code, "agree": true, "nonce": h.Nonce, "key": k.Public(), "sig": sig, "viewer": "app"}, &struct{}{})
}

// watch proves this is the same device, then follows the stream until it ends. It returns the reason, if there was one.
func (c *Client) watch(ctx context.Context, k Key, w, h int, dpr float64, squares func([]byte) error, note func(map[string]any)) (string, error) {
	hi, err := c.hello()
	if err != nil {
		return "", err
	}
	sig, err := k.Sign("glass-link v1 open\nlink: " + hi.ID + "\nnonce: " + hi.Nonce)
	if err != nil {
		return "", err
	}
	var t struct{ Ticket string }
	if err := c.json("POST", "/open", map[string]any{"nonce": hi.Nonce, "sig": sig}, &t); err != nil {
		return "", err
	}
	r, err := c.ask(ctx, "POST", "/stream", map[string]any{"ticket": t.Ticket, "w": w, "h": h, "dpr": dpr})
	if err != nil {
		return "", err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		var e struct{ Error string }
		json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&e)
		return "", errors.New(e.Error)
	}
	var head [5]byte
	for {
		if _, err := io.ReadFull(r.Body, head[:]); err != nil {
			return "", err
		}
		n := binary.BigEndian.Uint32(head[:])
		if n > 32<<20 {
			return "", errors.New("bad data")
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r.Body, b); err != nil {
			return "", err
		}
		if head[4] == 3 {
			if err := squares(b); err != nil {
				return "", err
			}
			continue
		}
		m := map[string]any{}
		json.Unmarshal(b, &m)
		if p, ok := m["pass"].(string); ok {
			c.mu.Lock()
			c.pass = p
			c.mu.Unlock()
		}
		if why, ok := m["ended"].(string); ok {
			return why, nil
		}
		note(m)
	}
}

func (c *Client) send(list []map[string]any) {
	c.json("POST", "/input", list, &struct{}{})
}

// Screen draws squares. Pixels are blue, green, red, unused: the order Windows wants.
type Screen struct {
	mu   sync.Mutex
	w, h int
	pix  []byte
	kept []byte // 4096 x 2048: squares we were asked to remember
}

const keptW, keptH = 4096, 2048

var errSquares = errors.New("bad picture data")

func (s *Screen) draw(b []byte) error {
	u := func(i int) int { return int(binary.BigEndian.Uint16(b[i*2:])) }
	if len(b) < 8 {
		return errSquares
	}
	w, h, n, d := u(0), u(1), u(2), u(3)
	start := (4 + n + 2*d) * 2
	if w == 0 || h == 0 || len(b) < start {
		return errSquares
	}
	var sheet *image.YCbCr
	if n > 0 {
		m, err := jpeg.Decode(bytes.NewReader(b[start:]))
		if err != nil {
			return err
		}
		ok := false
		if sheet, ok = m.(*image.YCbCr); !ok || sheet.Rect.Dx() < min(n, 32)*32 || sheet.Rect.Dy() < (n+31)/32*32 {
			return errSquares
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kept == nil {
		s.kept = make([]byte, keptW*keptH*4)
	}
	if s.w != w || s.h != h {
		s.w, s.h, s.pix = w, h, make([]byte, w*h*4)
	}
	place := func(slot int) int { return ((slot>>7)*32*keptW + slot%128*32) * 4 }
	for i := 0; i < n; i++ {
		slot := u(4 + i)
		if slot >= 8192 {
			return errSquares
		}
		o, sx, sy := place(slot), i%32*32, i/32*32
		for y := 0; y < 32; y++ {
			row := s.kept[o+y*keptW*4:]
			for x := 0; x < 32; x++ {
				yy, c := sheet.YOffset(sx+x, sy+y), sheet.COffset(sx+x, sy+y)
				l, cb, cr := int32(sheet.Y[yy])*0x10101, int32(sheet.Cb[c])-128, int32(sheet.Cr[c])-128
				p := row[x*4 : x*4+4 : x*4+4]
				p[0], p[1], p[2] = byteOf(l+116130*cb), byteOf(l-22554*cb-46802*cr), byteOf(l+91881*cr)
			}
		}
	}
	cols := (w + 31) / 32
	for i := 0; i < d; i++ {
		at, slot := u(4+n+2*i), u(5+n+2*i)
		x, y := at%cols*32, at/cols*32
		if slot >= 8192 || y >= h {
			return errSquares
		}
		o, wide := place(slot), min(32, w-x)*4
		for r := 0; r < min(32, h-y); r++ {
			copy(s.pix[((y+r)*w+x)*4:][:wide], s.kept[o+r*keptW*4:])
		}
	}
	return nil
}

func byteOf(v int32) byte { return byte(max(0, min(255, v>>16))) }
