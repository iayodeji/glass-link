// Glass link: share a site as live pictures, with your terms signed by the viewer's device.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/viewer.html
var viewerPage string

//go:embed web/owner.html
var ownerPage string

//go:embed web/detect.js
var detectJS string

//go:embed web/overlay.js
var overlayJS string

type Server struct {
	st         *Store
	public     *url.URL
	owner, raw string
	rawAddr    string
	ch         Challenges
	mu         sync.Mutex
	live       map[string]*View  // link id: who is viewing
	tickets    map[string]ticket // single use: opens one stream
	starting   sync.Mutex
	browser    *Browser
	maxViewers int
	appFile    string // the Windows viewer, offered on links that need it
}
type ticket struct {
	link string
	till time.Time
}

func (s *Server) getBrowser() (*Browser, error) {
	s.starting.Lock()
	defer s.starting.Unlock()
	if s.browser != nil && s.browser.alive() {
		return s.browser, nil
	}
	b, err := startBrowser()
	if err == nil {
		s.browser = b
	}
	return b, err
}

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, code int, msg string) { answer(w, code, obj{"error": msg}) }

func page(w http.ResponseWriter, html string) {
	n := random(12)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", strings.ReplaceAll("default-src 'none'; script-src 'nonce-N'; style-src 'nonce-N'; connect-src 'self' blob:; img-src blob:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'", "nonce-N", "nonce-"+n))
	fmt.Fprint(w, strings.ReplaceAll(html, "NONCE", n))
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Robots-Tag", "noindex, nofollow, noarchive, nosnippet, noai, noimageai")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	if s.public.Scheme == "https" {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
	if r.Host != s.public.Host {
		fail(w, 404, "Nothing here.")
		return
	}
	if r.Method == "POST" {
		if r.Header.Get("Origin") != s.public.Scheme+"://"+s.public.Host {
			fail(w, 403, "Not allowed.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	}
	p := append(strings.Split(strings.Trim(r.URL.Path, "/"), "/"), "", "", "", "")
	switch {
	case r.URL.Path == "/robots.txt":
		fmt.Fprint(w, "User-agent: *\nDisallow: /\n")
	case p[0] == "owner" && same(p[1], s.owner):
		s.ownerArea(w, r, p[2], p[3])
	case p[0] == "s" && p[1] != "":
		if l := s.st.find(func(l *Link) bool { return same(l.Token, p[1]) }); l != nil {
			s.visitor(w, r, l, p[2])
			return
		}
		fallthrough
	default:
		fail(w, 404, "Nothing here.")
	}
}

func (s *Server) address(r *http.Request) string {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	// Behind your own HTTPS proxy the real address arrives in a header. Trust it only from this machine.
	if f := r.Header.Get("X-Forwarded-For"); f != "" && net.ParseIP(ip).IsLoopback() {
		parts := strings.Split(f, ",")
		return strings.TrimSpace(parts[len(parts)-1])
	}
	return ip
}

func (s *Server) visitor(w http.ResponseWriter, r *http.Request, l *Link, act string) {
	if act == "" {
		page(w, viewerPage)
		return
	}
	var over bool
	var device, email string
	s.st.change(func() { over, device, email = l.over(), l.Device, l.Email })
	if over {
		fail(w, 410, "This link has ended. Ask for a new one.")
		return
	}
	var in struct {
		Email, Code, Nonce, Key, Sig, Viewer string
		Agree                                bool
	}
	post := r.Method == "POST"
	// We can't prove the app is the real one. But the viewer signs which one they used, so faking it is a signed lie.
	if l.App && post && r.Header.Get("X-Glass-App") != "1" {
		fail(w, 403, "This preview opens only in the Glass Link app for Windows.")
		return
	}
	switch {
	case act == "app" && s.appFile != "":
		w.Header().Set("Content-Disposition", `attachment; filename="glasslink-viewer.exe"`)
		http.ServeFile(w, r, s.appFile)
	case act == "hello":
		answer(w, 200, obj{"id": l.ID, "nonce": s.ch.give(l.ID), "work": l.WorkHash, "terms": Terms, "claimed": device != "", "app": l.App, "appFile": s.appFile != ""})

	case act == "enter" && post: // first visit: the code, the terms and a signature, once
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, 400, "Something went wrong.")
			return
		}
		if !in.Agree {
			fail(w, 400, "Please accept the terms first.")
			return
		}
		got := strings.ToLower(strings.TrimSpace(in.Email))
		if !s.ch.take(l.ID, in.Nonce) {
			fail(w, 400, "That took too long. Please try again.")
			return
		}
		if in.Viewer != "app" && (in.Viewer != "browser" || l.App) {
			fail(w, 400, "Something went wrong.")
			return
		}
		text := acceptText(l.ID, l.WorkHash, got, in.Viewer, in.Nonce)
		if checkSig(in.Key, text, in.Sig) != nil {
			fail(w, 400, "This device could not sign the terms.")
			return
		}
		ev, code, msg := random(9), 200, ""
		s.st.change(func() {
			switch {
			case l.Tries >= 5:
				code, msg = 429, "Too many wrong codes. Ask for a new link."
			case l.Device != "":
				code, msg = 409, "This link already belongs to another device. Ask the owner to move it."
			case got != email || l.Code == "" || !same(l.Code, s.st.mac("code"+l.ID+strings.TrimSpace(in.Code))):
				l.Tries++
				l.note("Wrong email or code")
				code, msg = 403, "That email and code do not match."
			default:
				// Save the proof first. No proof, no entry.
				raw, _ := json.MarshalIndent(Evidence{text, in.Key, in.Sig, time.Now().UTC(), s.address(r), r.UserAgent()}, "", " ")
				if err := os.WriteFile(filepath.Join(s.st.dir, "evidence-"+ev+".json"), raw, 0o600); err != nil {
					log.Println("could not save evidence:", err)
					code, msg = 500, "Something went wrong. Please try again."
					return
				}
				l.Device, l.Code, l.Tries = in.Key, "", 0
				l.Evidence = append(l.Evidence, ev)
				l.note("Signed the terms on a new device, in the " + in.Viewer)
			}
		})
		if msg != "" {
			fail(w, code, msg)
			return
		}
		answer(w, 200, obj{"ok": true})

	case act == "open" && post: // every visit: prove it is the same device, get a one-use ticket
		if json.NewDecoder(r.Body).Decode(&in) != nil || !s.ch.take(l.ID, in.Nonce) || device == "" || checkSig(device, openText(l.ID, in.Nonce), in.Sig) != nil {
			fail(w, 401, "This link belongs to another device.")
			return
		}
		t := random(24)
		s.mu.Lock()
		for k, x := range s.tickets {
			if time.Now().After(x.till) {
				delete(s.tickets, k)
			}
		}
		s.tickets[t] = ticket{l.ID, time.Now().Add(30 * time.Second)}
		s.mu.Unlock()
		answer(w, 200, obj{"ticket": t})

	case act == "stream" && post:
		s.stream(w, r, l)

	case act == "input" && post:
		s.mu.Lock()
		v := s.live[l.ID]
		s.mu.Unlock()
		var list []input
		if v == nil || !same(r.Header.Get("X-Pass"), v.pass) {
			fail(w, 401, "Open the preview first.")
			return
		}
		if json.NewDecoder(r.Body).Decode(&list) != nil || len(list) > 80 {
			fail(w, 400, "Something went wrong.")
			return
		}
		if why := v.arrive(list); why != "" {
			s.st.change(func() { l.Paused = why; l.note("Paused: " + why) })
			v.tell(obj{"paused": true})
		}
		answer(w, 200, obj{})
	default:
		fail(w, 404, "Nothing here.")
	}
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request, l *Link) {
	var in struct {
		Ticket    string
		W, H, DPR float64
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		fail(w, 400, "Something went wrong.")
		return
	}
	num := func(v, lo, hi float64) float64 {
		if math.IsNaN(v) {
			return lo
		}
		return clamp(v, lo, hi)
	}
	// Only zooms where squares line up after scrolling, and never more than the viewer can remember.
	vw, vh, dpr := int(num(in.W, 320, 2560)), int(num(in.H, 400, 1600)), 1.0
	for _, z := range []float64{1.25, 1.5, 2} {
		if in.DPR >= z-.06 && float64(vw)*z <= 3000 && float64(vh)*z <= 1900 {
			dpr = z
		}
	}
	v := newView(l, vw, vh, dpr)
	v.pass = random(18)
	s.mu.Lock()
	t, ok := s.tickets[in.Ticket]
	delete(s.tickets, in.Ticket)
	ok = ok && t.link == l.ID && time.Now().Before(t.till)
	old := s.live[l.ID]
	full := ok && old == nil && len(s.live) >= s.maxViewers
	if ok && !full {
		s.live[l.ID] = v
	}
	s.mu.Unlock()
	if !ok {
		fail(w, 401, "This link belongs to another device.")
		return
	}
	if full {
		fail(w, 503, "Too many people are viewing right now. Try again soon.")
		return
	}
	if old != nil {
		old.close("Opened in another window.")
	}
	s.st.change(func() { v.paused = l.Paused != ""; l.note("Started viewing") })
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	v.tell(obj{"pass": v.pass, "paused": v.paused})
	go func() {
		b, err := s.getBrowser()
		if err == nil {
			name, _ := json.Marshal(l.Name)
			o := strings.NewReplacer(`"@@NAME"`, string(name), `"@@CHIPS"`, `"`+s.st.marks(l)+`"`).Replace(overlayJS)
			err = v.start(b, "http://"+s.rawAddr+"/"+l.ID+"/"+url.PathEscape(l.File), s.raw, o)
		}
		if err != nil {
			log.Println("view failed:", err)
			s.st.note(l, "Could not start: "+err.Error())
			v.close("Could not start the preview.")
		}
	}()
	v.serve(w, r)
	s.mu.Lock()
	if s.live[l.ID] == v {
		delete(s.live, l.ID)
	}
	s.mu.Unlock()
	v.drop()
	s.st.note(l, "Stopped viewing")
}

func (s *Server) ownerArea(w http.ResponseWriter, r *http.Request, act, id string) {
	pub := func(l *Link) obj {
		s.mu.Lock()
		live := s.live[l.ID] != nil
		s.mu.Unlock()
		log := []entry{}
		for i := len(l.Log) - 1; i >= 0 && len(log) < 6; i-- {
			log = append(log, l.Log[i])
		}
		return obj{"id": l.ID, "name": l.Name, "email": l.Email, "file": l.File, "link": s.public.String() + "/s/" + l.Token, "until": l.Until.UnixMilli(), "over": l.over(), "paused": l.Paused, "app": l.App, "live": live, "claimed": l.Device != "", "log": log, "files": l.Files, "hash": l.WorkHash, "evidence": l.Evidence}
	}
	post := r.Method == "POST"
	switch {
	case act == "":
		page(w, strings.Replace(ownerPage, "/*DETECT*/", detectJS, 1))
	case act == "list":
		out := []obj{}
		s.st.change(func() {
			for i := len(s.st.links) - 1; i >= 0; i-- {
				out = append(out, pub(s.st.links[i]))
			}
		})
		answer(w, 200, out)
	case act == "marks":
		out := []obj{}
		s.st.change(func() {
			for _, l := range s.st.links {
				out = append(out, obj{"id": l.ID, "name": l.Name, "chips": s.st.marks(l)})
			}
		})
		answer(w, 200, out)
	case act == "evidence":
		if s.st.find(func(l *Link) bool {
			for _, e := range l.Evidence {
				if e == id {
					return true
				}
			}
			return false
		}) == nil {
			fail(w, 404, "Nothing here.")
			return
		}
		raw, err := os.ReadFile(filepath.Join(s.st.dir, "evidence-"+id+".json"))
		if err != nil {
			fail(w, 404, "The evidence file is missing.")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="evidence-`+id+`.json"`)
		w.Write(raw)
	case act == "share" && post:
		var in struct{ Path, Name, Email, Hours, Opens string }
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, 400, "Something went wrong.")
			return
		}
		f, _ := filepath.Abs(strings.Trim(strings.TrimSpace(in.Path), `"`))
		name, email := []rune(strings.TrimSpace(in.Name)), strings.ToLower(strings.TrimSpace(in.Email))
		if len(name) == 0 || !strings.Contains(email, "@") || strings.ContainsAny(email, " \n\r\t") {
			fail(w, 400, "Add a name and an email.")
			return
		}
		if st, err := os.Stat(f); err != nil || st.IsDir() || !strings.HasPrefix(strings.ToLower(filepath.Ext(f)), ".htm") {
			fail(w, 400, "Pick an .html file that exists on the server.")
			return
		}
		hours, _ := strconv.Atoi(in.Hours)
		root := filepath.Dir(f)
		hash, list, err := fingerprint(root)
		if err != nil {
			fail(w, 500, "Could not read the folder: "+err.Error())
			return
		}
		l := &Link{ID: random(9), Token: random(24), Name: string(name[:min(40, len(name))]), Email: email, Root: root, File: filepath.Base(f), Made: time.Now(), Until: time.Now().Add(time.Duration(max(1, min(720, hours))) * time.Hour), Files: len(list), WorkHash: hash, App: in.Opens == "app"}
		os.WriteFile(filepath.Join(s.st.dir, "work-"+l.ID+".txt"), []byte(strings.Join(list, "\n")), 0o600)
		code := s.st.newCode(l)
		var out obj
		s.st.change(func() { l.note("Link made"); s.st.links = append(s.st.links, l); out = pub(l) })
		out["code"] = code
		answer(w, 200, out)
	case post && (act == "end" || act == "resume" || act == "move"):
		l := s.st.find(func(l *Link) bool { return l.ID == id })
		if l == nil {
			fail(w, 404, "Nothing here.")
			return
		}
		s.mu.Lock()
		v := s.live[l.ID]
		s.mu.Unlock()
		code := ""
		s.st.change(func() {
			switch act {
			case "end":
				l.Ended = true
				l.note("You ended the link")
			case "resume":
				l.Paused = ""
				l.note("You let them continue")
			case "move":
				l.Device, l.Tries, l.Paused = "", 0, ""
				code = s.st.newCode(l)
				l.note("You allowed one new device")
			}
		})
		if v != nil {
			switch act {
			case "end":
				v.close("This link has ended.")
			case "resume":
				v.resume()
			case "move":
				v.close("The owner moved this link to another device.")
			}
		}
		var out obj
		s.st.change(func() { out = pub(l) })
		if code != "" {
			out["code"] = code
		}
		answer(w, 200, out)
	default:
		fail(w, 404, "Nothing here.")
	}
}

// original serves the real files. Only the hidden browser knows the key, and it never leaves this machine.
func (s *Server) original(w http.ResponseWriter, r *http.Request) {
	id, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	l := s.st.find(func(l *Link) bool { return l.ID == id })
	if !same(r.Header.Get("X-Glass"), s.raw) || l == nil || rest == "" {
		http.NotFound(w, r)
		return
	}
	for _, part := range strings.Split(rest, "/") {
		if strings.HasPrefix(part, ".") {
			http.NotFound(w, r)
			return
		}
	}
	// os.Root refuses anything outside the shared folder, including through shortcuts and "..".
	root, err := os.OpenRoot(l.Root)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(rest))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, rest, st.ModTime(), f)
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// listen takes the usual address. If another program has it, it takes the next one; if we are already running, it says where.
func listen(owner string) (ln net.Listener, running string, err error) {
	if a := os.Getenv("GLASS_LISTEN"); a != "" {
		ln, err = net.Listen("tcp", a)
		return
	}
	for port := 4600; port < 4620; port++ {
		a := fmt.Sprintf("127.0.0.1:%d", port)
		if ln, err = net.Listen("tcp", a); err == nil {
			return
		}
		page := "http://" + a + "/owner/" + owner
		if r, e := (&http.Client{Timeout: 2 * time.Second}).Get(page + "/list"); e == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				return nil, page, nil
			}
		}
	}
	return
}

// show opens a page in the owner's usual browser.
func show(page string) {
	if runtime.GOOS == "windows" {
		exec.Command("rundll32", "url.dll,FileProtocolHandler", page).Start()
	}
}

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) == 3 && os.Args[1] == "verify" {
		if err := verifyFile(os.Args[2]); err != nil {
			fmt.Println("NOT VALID:", err)
			os.Exit(1)
		}
		fmt.Println("Valid: this exact text was signed by this device key.")
		return
	}
	// Windows can map these to the wrong type in its registry, which would stop scripts from running.
	for k, v := range map[string]string{".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".svg": "image/svg+xml", ".woff2": "font/woff2", ".woff": "font/woff"} {
		mime.AddExtensionType(k, v)
	}
	st, err := openStore(env("GLASS_DATA", "data"))
	if err != nil {
		log.Fatal(err)
	}
	open := len(os.Args) == 2 && os.Args[1] == "--open"
	ownerKey := st.mac("owner")[:40]
	ln, running, err := listen(ownerKey)
	if running != "" {
		fmt.Println("Glass link is already running. Your page: " + running)
		if open {
			show(running)
		}
		return
	}
	if err != nil {
		log.Fatal("Could not start: ", err)
	}
	pub, err := url.Parse(strings.TrimRight(env("GLASS_URL", "http://"+ln.Addr().String()), "/"))
	if err != nil || pub.Host == "" {
		log.Fatal("GLASS_URL must look like https://preview.example.com")
	}
	if host := pub.Hostname(); pub.Scheme != "https" && host != "127.0.0.1" && host != "localhost" {
		log.Fatal("Device keys need https. Put this behind an HTTPS proxy and set GLASS_URL to the https address.")
	}
	most, _ := strconv.Atoi(env("GLASS_VIEWERS", "3"))
	s := &Server{st: st, public: pub, owner: ownerKey, raw: random(24), ch: Challenges{m: map[string]challenge{}}, live: map[string]*View{}, tickets: map[string]ticket{}, maxViewers: max(1, most)}
	exe, _ := os.Executable()
	if f := env("GLASS_APP", filepath.Join(filepath.Dir(exe), "glasslink-viewer.exe")); f != "" {
		if _, err := os.Stat(f); err == nil {
			s.appFile = f
		}
	}
	rl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	s.rawAddr = rl.Addr().String()
	go http.Serve(rl, http.HandlerFunc(s.original))
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() { // links end on time, even while someone is looking
		for range time.Tick(time.Second) {
			s.mu.Lock()
			now := []*View{}
			for _, v := range s.live {
				now = append(now, v)
			}
			s.mu.Unlock()
			for _, v := range now {
				var over bool
				st.change(func() { over = v.link.over() })
				if over {
					v.close("This link has ended.")
				}
			}
		}
	}()
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM) // servers stop programs with SIGTERM
	go func() {
		<-quit
		c, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		s.mu.Lock()
		for _, v := range s.live {
			v.close("The preview was closed.")
		}
		s.mu.Unlock()
		srv.Shutdown(c)
		s.starting.Lock()
		if s.browser != nil {
			s.browser.stop()
		}
		st.write()
		os.Exit(0)
	}()
	fmt.Println("Your page: " + pub.String() + "/owner/" + s.owner)
	if open {
		fmt.Println("Keep this window open while people are viewing. Press Ctrl+C to stop.")
		show(pub.String() + "/owner/" + s.owner)
	}
	log.Fatal(srv.Serve(ln))
}
