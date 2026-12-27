package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
)

type obj = map[string]any

type reply struct {
	result json.RawMessage
	err    error
}

type event struct {
	method string
	params json.RawMessage
}

// tail keeps the last thing the browser said, so we can explain why it closed.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 1500 {
		t.b = t.b[len(t.b)-1500:]
	}
	return len(p), nil
}

// Browser is one hidden Chromium or Edge, shared by all viewers. Each viewer gets a separate, private context.
type Browser struct {
	cmd    *exec.Cmd
	in     *os.File
	dir    string
	mu     sync.Mutex
	id     int64
	wait   map[int64]chan reply
	events map[string]chan event
	gone   chan struct{}

	stopping atomic.Bool
}

var errGone = errors.New("the hidden browser closed")

func findBrowser() string {
	for _, p := range []string{os.Getenv("GLASS_BROWSER"), `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`, `C:\Program Files\Google\Chrome\Application\chrome.exe`, "/usr/bin/chromium", "/usr/bin/chromium-browser", "/usr/bin/google-chrome", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"} {
		if p != "" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

func startBrowser() (*Browser, error) {
	bin := findBrowser()
	if bin == "" {
		return nil, errors.New("no Chromium, Chrome or Edge found; set GLASS_BROWSER to its path")
	}
	dir, err := os.MkdirTemp("", "glass-")
	if err != nil {
		return nil, err
	}
	// Only this computer can be reached: a shared page can't call out or be sent anywhere else.
	cmd, w, r, err := startPiped(bin, []string{"--headless=new", "--user-data-dir=" + dir, "--no-first-run", "--disable-extensions", "--disable-sync", "--disable-background-networking", "--mute-audio", "--hide-scrollbars", "--disable-smooth-scrolling", "--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1", "about:blank"})
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	b := &Browser{cmd: cmd, in: w, dir: dir, wait: map[int64]chan reply{}, events: map[string]chan event{}, gone: make(chan struct{})}
	go b.read(bufio.NewReaderSize(r, 1<<20))
	if _, err := b.call("", "Browser.getVersion", nil, 20*time.Second); err != nil {
		b.stop()
		return nil, err
	}
	return b, nil
}

func (b *Browser) read(r *bufio.Reader) {
	for {
		raw, err := r.ReadBytes(0)
		if err != nil {
			break
		}
		var m struct {
			ID        int64
			SessionID string `json:"sessionId"`
			Method    string
			Params    json.RawMessage
			Result    json.RawMessage
			Error     *struct{ Message string }
		}
		if json.Unmarshal(raw[:len(raw)-1], &m) != nil {
			continue
		}
		b.mu.Lock()
		if m.ID != 0 {
			c := b.wait[m.ID]
			delete(b.wait, m.ID)
			if c != nil {
				rep := reply{result: m.Result}
				if m.Error != nil {
					rep.err = errors.New(m.Error.Message)
				}
				c <- rep
			}
		} else if c := b.events[m.SessionID]; c != nil {
			select {
			case c <- event{m.Method, m.Params}:
			default: // a stuck viewer must not hold up everyone else
			}
		}
		b.mu.Unlock()
	}
	close(b.gone)
	err := b.cmd.Wait()
	if t := b.cmd.Stderr.(*tail); !b.stopping.Load() {
		t.mu.Lock()
		log.Printf("the hidden browser closed by itself (%v). It last said: %s", err, t.b)
		t.mu.Unlock()
	}
	os.RemoveAll(b.dir)
}

// send does not wait for an answer unless the caller reads from the returned channel.
func (b *Browser) send(session, method string, params any) chan reply {
	c := make(chan reply, 1)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.id++
	m := obj{"id": b.id, "method": method}
	if params != nil {
		m["params"] = params
	}
	if session != "" {
		m["sessionId"] = session
	}
	raw, _ := json.Marshal(m)
	b.wait[b.id] = c
	if _, err := b.in.Write(append(raw, 0)); err != nil {
		delete(b.wait, b.id)
		c <- reply{err: errGone}
	}
	return c
}

func (b *Browser) call(session, method string, params any, limit time.Duration) (json.RawMessage, error) {
	select {
	case r := <-b.send(session, method, params):
		return r.result, r.err
	case <-b.gone:
		return nil, errGone
	case <-time.After(limit):
		return nil, errors.New(method + " took too long")
	}
}

func (b *Browser) alive() bool {
	select {
	case <-b.gone:
		return false
	default:
		return true
	}
}

func (b *Browser) stop() {
	b.stopping.Store(true)
	b.send("", "Browser.close", nil)
	select {
	case <-b.gone:
	case <-time.After(4 * time.Second):
		b.cmd.Process.Kill()
	}
	time.Sleep(200 * time.Millisecond)
	os.RemoveAll(b.dir)
}

// Page is one viewer's private tab.
type Page struct {
	b                        *Browser
	session, target, context string
	events                   chan event
}

func (b *Browser) page() (*Page, error) {
	p := &Page{b: b, events: make(chan event, 256)}
	step := func(method string, params any, out any) error {
		raw, err := b.call("", method, params, 15*time.Second)
		if err == nil && out != nil {
			err = json.Unmarshal(raw, out)
		}
		return err
	}
	var c struct{ BrowserContextID string }
	if err := step("Target.createBrowserContext", obj{"disposeOnDetach": true}, &c); err != nil {
		return nil, err
	}
	p.context = c.BrowserContextID
	var t struct{ TargetID string }
	var s struct{ SessionID string }
	err := step("Browser.setDownloadBehavior", obj{"behavior": "deny", "browserContextId": p.context}, nil)
	if err == nil {
		err = step("Target.createTarget", obj{"url": "about:blank", "browserContextId": p.context}, &t)
	}
	if err == nil {
		err = step("Target.attachToTarget", obj{"targetId": t.TargetID, "flatten": true}, &s)
	}
	if err != nil {
		p.close()
		return nil, err
	}
	p.target, p.session = t.TargetID, s.SessionID
	b.mu.Lock()
	b.events[p.session] = p.events
	b.mu.Unlock()
	return p, nil
}

func (p *Page) call(method string, params any) (json.RawMessage, error) {
	return p.b.call(p.session, method, params, 15*time.Second)
}
func (p *Page) send(method string, params any) { p.b.send(p.session, method, params) }
func (p *Page) close() {
	p.b.mu.Lock()
	delete(p.b.events, p.session)
	p.b.mu.Unlock()
	p.b.send("", "Target.disposeBrowserContext", obj{"browserContextId": p.context})
}
