// The protected viewer: the same picture stream as the web page, in a window Windows keeps out of screenshots.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32, gdi32, kernel32 = syscall.NewLazyDLL("user32.dll"), syscall.NewLazyDLL("gdi32.dll"), syscall.NewLazyDLL("kernel32.dll")
	protection              = "on"
)

// call runs a Windows function. The directive keeps anything we point Windows at alive and in place until it returns.
//
//go:uintptrescapes
func call(d *syscall.LazyDLL, name string, a ...uintptr) uintptr {
	r, _, _ := d.NewProc(name).Call(a...)
	return r
}

const blackInCaptures = 1 // WDA_MONITOR: shown on the real screen, black in every capture

type rect struct{ L, T, R, B int32 }
type point struct{ X, Y int32 }
type message struct {
	Hwnd    uintptr
	Msg     uint32
	W, L    uintptr
	Time    uint32
	Pt      point
	private uint32
}
type class struct {
	Size, Style              uint32
	Proc                     uintptr
	ClsExtra, WndExtra       int32
	Inst, Icon, Cursor, Back uintptr
	Menu, Name               *uint16
	IconSm                   uintptr
}
type paint struct {
	Hdc                uintptr
	Erase              int32
	Rect               rect
	Restore, IncUpdate int32
	Reserved           [32]byte
}
type bitmapInfo struct {
	Size                    uint32
	W, H                    int32
	Planes, Bits            uint16
	Comp, Image             uint32
	XPM, YPM                int32
	Used, Important, Colour uint32
}

type App struct {
	hwnd   uintptr
	c      *Client
	key    *chipKey
	screen Screen
	mu     sync.Mutex
	stop   context.CancelFunc
	run    int
	css    [2]float64 // window size the site sees
	notice string
	cursor string
	out    chan map[string]any
	moved  time.Time
	high   uint16
	log    *os.File
	drawn  int
}

func (a *App) say(f string, v ...any) {
	if a.log != nil {
		fmt.Fprintf(a.log, f+"\n", v...)
	}
}

func (a *App) refresh() { call(user32, "InvalidateRect", a.hwnd, 0, 0) }

func (a *App) tell(text string) {
	a.mu.Lock()
	a.notice = text
	a.mu.Unlock()
	a.refresh()
}

// connect starts watching at the window's current size, replacing any earlier stream.
func (a *App) connect() {
	var r rect
	call(user32, "GetClientRect", a.hwnd, uintptr(unsafe.Pointer(&r)))
	if r.R < 50 || r.B < 50 {
		return // minimised
	}
	dpr := float64(call(user32, "GetDpiForWindow", a.hwnd)) / 96
	w, h := max(320, int(float64(r.R)/dpr)), max(400, int(float64(r.B)/dpr))
	ctx, stop := context.WithCancel(context.Background())
	a.mu.Lock()
	if a.stop != nil {
		a.stop()
	}
	a.stop, a.css = stop, [2]float64{float64(w), float64(h)}
	a.run++
	mine := a.run
	a.mu.Unlock()
	a.tell("Opening")
	go func() {
		why, err := a.c.watch(ctx, a.key, w, h, dpr, func(b []byte) error {
			if err := a.screen.draw(b); err != nil {
				return err
			}
			a.mu.Lock()
			a.drawn++
			n := a.drawn
			if a.notice == "Opening" {
				a.notice = ""
			}
			a.mu.Unlock()
			a.refresh()
			a.out <- map[string]any{"t": "a"}
			a.say("drawn %d", n)
			return nil
		}, func(m map[string]any) {
			if c, ok := m["cursor"].(string); ok {
				a.mu.Lock()
				a.cursor = c
				a.mu.Unlock()
			}
			if p, ok := m["paused"].(bool); ok && p {
				a.tell("Paused\nThe owner has been asked to check in. Stay here and it will carry on.")
			} else if ok && m["pass"] == nil {
				a.tell("")
			}
		})
		a.mu.Lock()
		current := a.run == mine
		a.mu.Unlock()
		if !current {
			return // replaced by a newer stream
		}
		if why == "" {
			why = "The connection was lost. Resize the window to try again."
			if err != nil && strings.HasSuffix(err.Error(), ".") {
				why = err.Error()
			}
		}
		a.say("ended %s", why)
		a.tell("Preview closed\n" + why)
	}()
}

func (a *App) sender() {
	for e := range a.out {
		list := []map[string]any{e}
		for len(list) < 60 {
			select {
			case e = <-a.out:
				list = append(list, e)
				continue
			default:
			}
			break
		}
		a.c.send(list)
	}
}

func (a *App) input(e map[string]any) {
	select {
	case a.out <- e:
	default:
	}
}

func lo(l uintptr) int32 { return int32(int16(l & 0xffff)) }
func hi(l uintptr) int32 { return int32(int16(l >> 16 & 0xffff)) }

func (a *App) at(x, y int32) map[string]any {
	var r rect
	call(user32, "GetClientRect", a.hwnd, uintptr(unsafe.Pointer(&r)))
	a.mu.Lock()
	defer a.mu.Unlock()
	return map[string]any{"x": float64(x) * a.css[0] / float64(max(1, r.R)), "y": float64(y) * a.css[1] / float64(max(1, r.B))}
}

var named = map[uintptr]string{8: "Backspace", 9: "Tab", 13: "Enter", 27: "Escape", 33: "PageUp", 34: "PageDown", 35: "End", 36: "Home", 37: "ArrowLeft", 38: "ArrowUp", 39: "ArrowRight", 40: "ArrowDown", 46: "Delete"}

func (a *App) proc(h uintptr, msg uint32, w, l uintptr) uintptr {
	switch msg {
	case 0x0F: // paint
		a.paint(h)
		return 0
	case 0x14: // we paint every pixel ourselves
		return 1
	case 0x20: // cursor
		if l&0xffff == 1 {
			a.mu.Lock()
			id := map[string]uintptr{"pointer": 32649, "text": 32513}[a.cursor]
			a.mu.Unlock()
			if id == 0 {
				id = 32512
			}
			call(user32, "SetCursor", call(user32, "LoadCursorW", 0, id))
			return 1
		}
	case 0x200:
		if time.Since(a.moved) > 30*time.Millisecond {
			a.moved = time.Now()
			e := a.at(lo(l), hi(l))
			e["t"] = "m"
			a.input(e)
		}
		return 0
	case 0x201, 0x202:
		e := a.at(lo(l), hi(l))
		e["n"], e["t"] = 1, "d"
		if msg == 0x201 {
			call(user32, "SetCapture", h)
		} else {
			e["t"] = "u"
			call(user32, "ReleaseCapture")
		}
		a.input(e)
		return 0
	case 0x20A:
		p := point{lo(l), hi(l)}
		call(user32, "ScreenToClient", h, uintptr(unsafe.Pointer(&p)))
		e := a.at(p.X, p.Y)
		e["t"], e["dx"], e["dy"] = "w", 0, -float64(hi(w))*100/120
		a.input(e)
		return 0
	case 0x100:
		if k := named[w]; k != "" {
			a.input(map[string]any{"t": "k", "key": k, "shift": call(user32, "GetKeyState", 16)&0x8000 != 0})
		}
	case 0x102:
		c := uint16(w)
		if utf16.IsSurrogate(rune(c)) {
			if a.high == 0 {
				a.high = c
				return 0
			}
			r := utf16.DecodeRune(rune(a.high), rune(c))
			a.high = 0
			a.input(map[string]any{"t": "k", "key": string(r)})
		} else if c >= 32 && c != 127 {
			a.input(map[string]any{"t": "k", "key": string(rune(c))})
		}
		return 0
	case 0x05, 0x2E0: // resized, or moved to a screen with another zoom
		call(user32, "SetTimer", h, 1, 500, 0)
		a.refresh()
	case 0x113:
		if w == 1 {
			call(user32, "KillTimer", h, 1)
			a.connect()
		} else if !protected(h) { // someone found a way to switch it off: show nothing more
			a.say("protection lost")
			a.mu.Lock()
			a.run++
			if a.stop != nil {
				a.stop()
			}
			a.mu.Unlock()
			call(user32, "DestroyWindow", h)
		}
		return 0
	case 0x02:
		call(user32, "PostQuitMessage", 0)
		return 0
	}
	return call(user32, "DefWindowProcW", h, uintptr(msg), w, l)
}

func (a *App) paint(h uintptr) {
	var p paint
	dc := call(user32, "BeginPaint", h, uintptr(unsafe.Pointer(&p)))
	defer call(user32, "EndPaint", h, uintptr(unsafe.Pointer(&p)))
	var r rect
	call(user32, "GetClientRect", h, uintptr(unsafe.Pointer(&r)))
	a.mu.Lock()
	text := a.notice
	a.mu.Unlock()
	s := &a.screen
	s.mu.Lock()
	if text == "" && s.w > 0 {
		info := bitmapInfo{Size: 40, W: int32(s.w), H: -int32(s.h), Planes: 1, Bits: 32}
		if int(r.R) != s.w || int(r.B) != s.h {
			call(gdi32, "SetStretchBltMode", dc, 4)
		}
		call(gdi32, "StretchDIBits", dc, 0, 0, uintptr(r.R), uintptr(r.B), 0, 0, uintptr(s.w), uintptr(s.h), uintptr(unsafe.Pointer(&s.pix[0])), uintptr(unsafe.Pointer(&info)), 0, 0xCC0020)
	}
	blank := text != "" || s.w == 0
	s.mu.Unlock()
	if !blank {
		return
	}
	call(user32, "FillRect", dc, uintptr(unsafe.Pointer(&r)), dark)
	call(gdi32, "SelectObject", dc, font)
	call(gdi32, "SetBkMode", dc, 1)
	call(gdi32, "SetTextColor", dc, 0xEEEDEC)
	r.T = r.B/2 - 40
	call(user32, "DrawTextW", dc, ptr(text), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0x11)
}

func protected(h uintptr) bool {
	if protection != "on" {
		return true
	}
	var v uint32
	return call(user32, "GetWindowDisplayAffinity", h, uintptr(unsafe.Pointer(&v))) != 0 && v == blackInCaptures
}

var dark, font uintptr

func window(name, title string, style uintptr, w, h int32, back uintptr, proc func(h uintptr, msg uint32, w, l uintptr) uintptr) uintptr {
	inst := call(kernel32, "GetModuleHandleW", 0)
	c := class{Proc: syscall.NewCallback(proc), Inst: inst, Cursor: call(user32, "LoadCursorW", 0, 32512), Back: back, Name: u16(name)}
	c.Size = uint32(unsafe.Sizeof(c))
	call(user32, "RegisterClassExW", uintptr(unsafe.Pointer(&c)))
	return call(user32, "CreateWindowExW", 0, ptr(name), ptr(title), style, 0x80000000, 0x80000000, uintptr(w), uintptr(h), 0, 0, inst, 0)
}

func loop(dialog uintptr) {
	var m message
	for int32(call(user32, "GetMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0)) > 0 {
		if dialog != 0 && call(user32, "IsDialogMessageW", dialog, uintptr(unsafe.Pointer(&m))) != 0 {
			continue
		}
		call(user32, "TranslateMessage", uintptr(unsafe.Pointer(&m)))
		call(user32, "DispatchMessageW", uintptr(unsafe.Pointer(&m)))
	}
}

// unlock opens the link with this device's key, using the code the first time.
func unlock(link, email, code string) (*Client, *chipKey, error) {
	c, err := newClient(link)
	if err != nil {
		return nil, nil, err
	}
	h, err := c.hello()
	if err != nil {
		return nil, nil, err
	}
	if h.Claimed {
		k, err := openKey(h.ID, false)
		if err != nil {
			return nil, nil, fmt.Errorf("This link already belongs to another device. Ask the owner to move it.")
		}
		return c, k, nil
	}
	if strings.TrimSpace(code) == "" || strings.TrimSpace(email) == "" {
		return nil, nil, fmt.Errorf("The first time, enter your email and code too.")
	}
	k, err := openKey(h.ID, true)
	if err != nil {
		return nil, nil, err
	}
	if err := c.enter(k, email, strings.TrimSpace(code)); err != nil {
		k.forget()
		return nil, nil, err
	}
	return c, k, nil
}

func form() (c *Client, k *chipKey) {
	var hwnd uintptr
	box := map[string]uintptr{}
	text := func(h uintptr) string {
		b := make([]uint16, 2048)
		n := call(user32, "GetWindowTextW", h, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
		return syscall.UTF16ToString(b[:n])
	}
	scale := float64(call(user32, "GetDpiForSystem")) / 96
	px := func(v int) uintptr { return uintptr(int(float64(v) * scale)) }
	hwnd = window("GlassForm", "Open a private preview", 0x00CA0000, int32(px(480)), int32(px(470)), 16, func(h uintptr, msg uint32, w, l uintptr) uintptr {
		switch msg {
		case 0x138: // plain background behind labels
			call(gdi32, "SetBkMode", w, 1)
			return call(user32, "GetSysColorBrush", 15)
		case 0x111:
			if w&0xffff == 1 {
				set := func(s string) { call(user32, "SetWindowTextW", box["error"], ptr(s)) }
				if call(user32, "SendMessageW", box["agree"], 0xF0, 0, 0) != 1 {
					set("Please accept the terms first.")
					return 0
				}
				set("Opening")
				call(user32, "UpdateWindow", h)
				cc, kk, err := unlock(text(box["link"]), text(box["email"]), text(box["code"]))
				if err != nil {
					set(err.Error())
					return 0
				}
				c, k = cc, kk
				call(user32, "DestroyWindow", h)
				return 0
			}
		case 0x02:
			call(user32, "PostQuitMessage", 0)
			return 0
		}
		return call(user32, "DefWindowProcW", h, uintptr(msg), w, l)
	})
	add := func(class, label string, style uintptr, y, h, id int) uintptr {
		x := call(user32, "CreateWindowExW", 0, ptr(class), ptr(label), 0x50000000|style, px(24), px(y), px(416), px(h), hwnd, uintptr(id), 0, 0)
		call(user32, "SendMessageW", x, 0x30, font, 1)
		return x
	}
	for i, f := range [][2]string{{"link", "Preview link"}, {"email", "Your email (first time only)"}, {"code", "6-digit code (first time only)"}} {
		add("STATIC", f[1], 0, 18+i*66, 20, 0)
		box[f[0]] = add("EDIT", "", 0x00810080, 40+i*66, 28, 0)
	}
	box["agree"] = add("BUTTON", "I will not copy, record or rebuild this work, by hand or with AI. My visit is logged, my device signs this, and every screen carries my name.", 0x00012003, 214, 84, 0)
	add("BUTTON", "Open preview", 0x00010001, 308, 38, 1)
	box["error"] = add("STATIC", "", 0, 356, 50, 0)
	call(user32, "ShowWindow", hwnd, 5)
	call(user32, "SetFocus", box["link"])
	loop(hwnd)
	return c, k
}

func main() {
	runtime.LockOSThread()
	link, email, code := flag.String("link", "", "preview link"), flag.String("email", "", "your email, first time only"), flag.String("code", "", "6-digit code, first time only")
	accept, logTo := flag.Bool("accept-terms", false, "accept the terms shown in the window"), flag.String("log", "", "write what happens to this file")
	flag.Parse()
	call(user32, "SetProcessDpiAwarenessContext", ^uintptr(3)) // sharp on every screen
	dpi := call(user32, "GetDpiForSystem")
	dark = call(gdi32, "CreateSolidBrush", 0x1A1817)
	font = call(gdi32, "CreateFontW", uintptr(-int(dpi*11/72)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, ptr("Segoe UI"))
	a := &App{out: make(chan map[string]any, 256)}
	if *logTo != "" {
		a.log, _ = os.Create(*logTo)
	}
	if *link != "" && *accept {
		var err error
		if a.c, a.key, err = unlock(*link, *email, *code); err != nil {
			a.say("refused %s", err)
			os.Exit(1)
		}
	} else if a.c, a.key = form(); a.c == nil {
		return
	}
	// Fit whatever screen this is, leaving a little room around the window.
	var room rect
	call(user32, "SystemParametersInfoW", 0x30, 0, uintptr(unsafe.Pointer(&room)), 0)
	wide, tall := min(int32(1160*dpi/96), (room.R-room.L)*94/100), min(int32(780*dpi/96), (room.B-room.T)*94/100)
	a.hwnd = window("GlassView", "Private preview", 0x00CF0000, wide, tall, 0, func(h uintptr, msg uint32, w, l uintptr) uintptr {
		if a.hwnd == 0 {
			a.hwnd = h
		}
		return a.proc(h, msg, w, l)
	})
	// No protection, no picture: this happens before anything is fetched or shown.
	if protection == "on" && (call(user32, "SetWindowDisplayAffinity", a.hwnd, blackInCaptures) == 0 || !protected(a.hwnd)) {
		a.say("refused no protection")
		call(user32, "MessageBoxW", 0, ptr("This computer can't keep the preview out of screenshots, so it was not opened."), ptr("Private preview"), 0x30)
		return
	}
	a.say("window %d chip %v", a.hwnd, a.key.inChip)
	go a.sender()
	call(user32, "SetWindowPos", a.hwnd, 0, uintptr(room.L+(room.R-room.L-wide)/2), uintptr(room.T+(room.B-room.T-tall)/2), 0, 0, 0x5)
	call(user32, "ShowWindow", a.hwnd, 5)
	call(user32, "SetTimer", a.hwnd, 1, 10, 0)
	call(user32, "SetTimer", a.hwnd, 2, 1000, 0)
	loop(0)
	a.mu.Lock()
	if a.stop != nil {
		a.stop()
	}
	a.mu.Unlock()
}
