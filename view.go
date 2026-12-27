package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"log"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type input struct {
	T, Key string
	X, Y   float64
	DX, DY float64
	N      int
	Touch  int
	Shift  bool
}

// View is one person looking at one link. Only pictures go out, only coordinates and keys come in.
type View struct {
	link         *Link
	w, h         int
	dpr          float64
	pg           *Page
	frame        chan struct{} // there is a newer screen
	latest, held []byte        // newest screen; last one shown, kept for un-pausing
	got          chan struct{} // the viewer drew what we sent
	tiles        *Tiles        // what this viewer has
	notes        chan []byte
	queue        chan []input
	done         chan struct{}
	once         sync.Once
	mu           sync.Mutex
	paused       bool
	why          string
	pass         string
	gone         bool
	acts         []time.Time
	still        int
	moves        int
}

func newView(l *Link, w, h int, dpr float64) *View {
	return &View{link: l, w: w, h: h, dpr: dpr, frame: make(chan struct{}, 1), tiles: newTiles(), notes: make(chan []byte, 32), got: make(chan struct{}, 4), queue: make(chan []input, 64), done: make(chan struct{})}
}

func (v *View) isPaused() bool { v.mu.Lock(); defer v.mu.Unlock(); return v.paused }

func (v *View) tell(o obj) {
	raw, _ := json.Marshal(o)
	select {
	case v.notes <- raw:
	default:
	}
}

// picture keeps only the newest screen. Anything a slow viewer had no time for is skipped, never queued.
func (v *View) picture(b64 string) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return
	}
	v.mu.Lock()
	v.latest = raw
	v.mu.Unlock()
	v.offer()
}

func (v *View) offer() {
	select {
	case v.frame <- struct{}{}:
	default: // the writer already knows there is something newer
	}
}

// missing works out what this viewer needs to see the newest screen.
func (v *View) missing() []byte {
	v.mu.Lock()
	raw := v.latest
	if v.paused {
		raw = nil
	}
	v.latest = nil
	if v.paused {
		v.latest = v.held
	} else if raw != nil {
		v.held = raw
	}
	v.mu.Unlock()
	if raw == nil {
		return nil
	}
	start := time.Now()
	m, err := jpeg.Decode(bytes.NewReader(raw))
	y, ok := m.(*image.YCbCr)
	if err != nil || !ok {
		return nil
	}
	decoded := time.Now()
	b := v.tiles.update(y)
	if stats {
		log.Printf("tiles read=%.1fms pack=%.1fms in=%dKB out=%.1fKB", float64(decoded.Sub(start).Microseconds())/1000, float64(time.Since(decoded).Microseconds())/1000, len(raw)>>10, float64(len(b))/1024)
	}
	return b
}

func (v *View) close(why string) {
	v.once.Do(func() { v.mu.Lock(); v.why = why; v.mu.Unlock(); close(v.done) })
}

// serve writes the stream until either side leaves. Each piece: 4 bytes length, 1 byte type (2 note, 3 squares).
func (v *View) serve(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	put := func(kind byte, b []byte) bool {
		var h [5]byte
		binary.BigEndian.PutUint32(h[:], uint32(len(b)))
		h[4] = kind
		rc.SetWriteDeadline(time.Now().Add(20 * time.Second))
		if _, err := w.Write(h[:]); err != nil {
			return false
		}
		if _, err := w.Write(b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	// Send the first change at once. After that, never more than two screens the viewer has not confirmed,
	// and never faster than a normal connection can take. Whatever happens in between is skipped.
	waiting, next, sent := 0, time.Now(), time.Now()
	for {
		ready := v.frame
		var later <-chan time.Time
		if now := time.Now(); waiting >= 2 && now.Sub(sent) < 5*time.Second {
			ready, later = nil, time.After(5*time.Second-now.Sub(sent))
		} else if now.Before(next) {
			ready, later = nil, time.After(next.Sub(now))
		}
		select {
		case <-r.Context().Done():
			return
		case <-later:
		case <-v.got:
			waiting = max(0, waiting-1)
		case n := <-v.notes:
			if !put(2, n) {
				return
			}
		case <-ready:
			// Compared with what this viewer has right now, not with the last thing we drew.
			if b := v.missing(); b != nil {
				if !put(3, b) {
					return
				}
				sent = time.Now()
				waiting = min(waiting, 1) + 1
				next = sent.Add(min(150*time.Millisecond, time.Duration(len(b))*time.Second/pace))
			}
		case <-v.done:
			v.mu.Lock()
			why := v.why
			v.mu.Unlock()
			if why != "" {
				raw, _ := json.Marshal(obj{"ended": why})
				put(2, raw)
			}
			return
		}
	}
}

func (v *View) start(b *Browser, url, rawKey, overlay string) error {
	pg, err := b.page()
	if err != nil {
		return err
	}
	// They may have left while the tab was opening. Never leave a hidden tab behind.
	v.mu.Lock()
	v.pg = pg
	left := v.gone
	v.mu.Unlock()
	if left {
		pg.close()
		return nil
	}
	loaded := make(chan struct{}, 1)
	go v.watchPage(loaded)
	for _, s := range []struct {
		m string
		p any
	}{
		{"Page.enable", nil}, {"Network.enable", nil},
		{"Network.setExtraHTTPHeaders", obj{"headers": obj{"x-glass": rawKey}}},
		{"Emulation.setDeviceMetricsOverride", obj{"width": v.w, "height": v.h, "deviceScaleFactor": v.dpr, "mobile": false}},
		{"Page.addScriptToEvaluateOnNewDocument", obj{"source": overlay, "worldName": "glass"}},
		{"Page.navigate", obj{"url": url}},
	} {
		if _, err := pg.call(s.m, s.p); err != nil {
			return fmt.Errorf("%s: %w", s.m, err)
		}
	}
	// The browser swaps in a new page while it loads. Pictures can only start once that is done.
	select {
	case <-loaded:
	case <-time.After(8 * time.Second):
	case <-v.done:
		return nil
	}
	for i := 0; ; i++ {
		_, err = pg.call("Page.startScreencast", obj{"format": "jpeg", "quality": 95, "maxWidth": int(float64(v.w) * v.dpr), "maxHeight": int(float64(v.h) * v.dpr)})
		if err == nil || i > 20 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	go v.act()
	return nil
}

// drop closes the hidden tab once the viewer has gone.
func (v *View) drop() {
	v.close("")
	v.mu.Lock()
	defer v.mu.Unlock()
	v.gone = true
	if v.pg != nil {
		v.pg.close()
	}
}

func (v *View) watchPage(loaded chan struct{}) {
	var last string
	for {
		select {
		case <-v.done:
			return
		case e := <-v.pg.events:
			switch e.method {
			case "Page.loadEventFired":
				select {
				case loaded <- struct{}{}:
				default:
				}
			case "Page.screencastFrame":
				var f struct {
					Data      string
					SessionID int
				}
				if json.Unmarshal(e.params, &f) != nil {
					continue
				}
				v.pg.send("Page.screencastFrameAck", obj{"sessionId": f.SessionID})
				if f.Data != last {
					last = f.Data
					v.picture(f.Data)
				}
			case "Page.javascriptDialogOpening":
				v.pg.send("Page.handleJavaScriptDialog", obj{"accept": false})
			case "Page.windowOpen":
				go v.closePopups()
			}
		}
	}
}

func (v *View) closePopups() {
	time.Sleep(50 * time.Millisecond)
	raw, err := v.pg.b.call("", "Target.getTargets", nil, 5*time.Second)
	var t struct {
		TargetInfos []struct{ TargetID, BrowserContextID string }
	}
	if err == nil && json.Unmarshal(raw, &t) == nil {
		for _, x := range t.TargetInfos {
			if x.BrowserContextID == v.pg.context && x.TargetID != v.pg.target {
				v.pg.b.send("", "Target.closeTarget", obj{"targetId": x.TargetID})
			}
		}
	}
}

// arrive judges input the moment it lands, before the browser gets round to it.
// It catches careless agents, not careful ones: too fast for a person, or clicks with no pointer travel in between.
func (v *View) arrive(list []input) (alarm string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.paused {
		list = nil // nothing they do counts until the owner lets them continue
	}
	for _, e := range list {
		if e.T == "a" { // "got it": the last screen has been drawn
			select {
			case v.got <- struct{}{}:
			default:
			}
			continue
		}
		if e.T == "m" {
			v.moves++
			continue
		}
		if e.T != "d" && e.T != "k" {
			continue
		}
		now := time.Now()
		v.acts = append(v.acts, now)
		for len(v.acts) > 0 && now.Sub(v.acts[0]) > 15*time.Second {
			v.acts = v.acts[1:]
		}
		if e.T == "d" && e.Touch == 0 {
			if v.moves < 3 {
				v.still++
			} else {
				v.still = 0
			}
			v.moves = 0
		}
		if v.still >= 8 {
			alarm = "8 clicks in a row with no pointer movement between them"
		} else if len(v.acts) > 45 {
			alarm = "more than 45 clicks and key presses in 15 seconds"
		}
		if alarm != "" {
			v.paused = true
			return alarm
		}
	}
	if len(list) > 0 && (len(list) > 1 || list[0].T != "a") {
		select {
		case v.queue <- list:
		default:
		}
	}
	return ""
}

func (v *View) resume() {
	v.mu.Lock()
	v.paused, v.acts, v.still = false, nil, 0
	v.mu.Unlock()
	v.tell(obj{"paused": false})
	v.offer()
}

type key struct {
	code int
	text string
}

// pace is the speed we allow for, in bytes a second: 8 Mbps.
const pace = 1_000_000

var stats = os.Getenv("GLASS_STATS") != ""

var keys = map[string]key{"Enter": {13, "\r"}, "Backspace": {8, ""}, "Tab": {9, ""}, "Escape": {27, ""}, "Delete": {46, ""}, "ArrowLeft": {37, ""}, "ArrowUp": {38, ""}, "ArrowRight": {39, ""}, "ArrowDown": {40, ""}, "Home": {36, ""}, "End": {35, ""}, "PageUp": {33, ""}, "PageDown": {34, ""}}

func clamp(v, lo, hi float64) float64 { return min(hi, max(lo, v)) }

// scrollStep is the shortest scroll that moves the picture by whole squares at this zoom.
func (v *View) scrollStep() float64 {
	for s := 16.0; s <= 128; s += 16 {
		if math.Mod(s*v.dpr, tile) == 0 {
			return s
		}
	}
	return tile
}

func (v *View) act() {
	down, cursor := false, ""
	step, owedX, owedY := v.scrollStep(), 0.0, 0.0
	for {
		var list []input
		select {
		case <-v.done:
			return
		case list = <-v.queue:
		}
		var hover *input
		for i, e := range list {
			if v.isPaused() {
				break
			}
			x, y := clamp(e.X, 0, float64(v.w)), clamp(e.Y, 0, float64(v.h))
			mouse := func(kind string, more obj) {
				p := obj{"type": kind, "x": x, "y": y}
				for k, val := range more {
					p[k] = val
				}
				v.pg.call("Input.dispatchMouseEvent", p)
			}
			switch e.T {
			case "m":
				hover = &list[i]
				if down {
					mouse("mouseMoved", obj{"button": "left", "buttons": 1})
				} else {
					mouse("mouseMoved", nil)
				}
			case "d":
				down = true
				mouse("mousePressed", obj{"button": "left", "buttons": 1, "clickCount": max(1, min(3, e.N))})
			case "u":
				down = false
				mouse("mouseReleased", obj{"button": "left", "clickCount": max(1, min(3, e.N))})
			case "w":
				// Scroll in whole steps, so squares line up with ones the viewer already has. What is left over waits for the next turn.
				owedX, owedY = owedX+clamp(e.DX, -2000, 2000), owedY+clamp(e.DY, -2000, 2000)
				dx, dy := math.Round(owedX/step)*step, math.Round(owedY/step)*step
				if dx != 0 || dy != 0 {
					owedX, owedY = owedX-dx, owedY-dy
					mouse("mouseWheel", obj{"deltaX": dx, "deltaY": dy})
				}
			case "k":
				k, named := keys[e.Key]
				if !named {
					if utf8.RuneCountInString(e.Key) != 1 {
						continue
					}
					k.text = e.Key
				}
				p := obj{"type": "rawKeyDown", "key": e.Key}
				if named {
					p["code"], p["windowsVirtualKeyCode"] = e.Key, k.code
				}
				if e.Shift {
					p["modifiers"] = 8
				}
				if k.text != "" {
					p["type"], p["text"] = "keyDown", k.text
				}
				v.pg.call("Input.dispatchKeyEvent", p)
				delete(p, "text")
				p["type"] = "keyUp"
				v.pg.call("Input.dispatchKeyEvent", p)
			}
		}
		if hover == nil {
			continue
		}
		raw, err := v.pg.call("Runtime.evaluate", obj{"returnByValue": true, "expression": fmt.Sprintf(`(e=>{const c=e?getComputedStyle(e).cursor:'';return c==='pointer'||c==='text'?c:e?.closest('input:not([type=checkbox]),textarea')?'text':e?.closest('a,button,select')?'pointer':'default'})(document.elementFromPoint(%f,%f))`, clamp(hover.X, 0, float64(v.w)), clamp(hover.Y, 0, float64(v.h)))})
		var c struct{ Result struct{ Value string } }
		if err == nil && json.Unmarshal(raw, &c) == nil && c.Result.Value != cursor && strings.Contains(" pointer text default ", " "+c.Result.Value+" ") {
			cursor = c.Result.Value
			v.tell(obj{"cursor": cursor})
		}
	}
}
