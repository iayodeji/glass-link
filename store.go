package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type entry struct {
	At   time.Time `json:"at"`
	What string    `json:"what"`
}

// Link is one private preview for one person.
type Link struct {
	ID, Token, Name, Email, Root, File string
	Code                               string // a keyed hash; empty once it has been used
	Device                             string // public half of the one device allowed in
	Made, Until                        time.Time
	Ended                              bool
	App                                bool // opens only in the Windows app
	Paused                             string
	Tries                              int
	Files                              int
	WorkHash                           string
	Evidence                           []string
	Log                                []entry
}

func (l *Link) over() bool { return l.Ended || time.Now().After(l.Until) }

type Store struct {
	mu    sync.Mutex
	dir   string
	key   []byte
	links []*Link
	dirty chan struct{}
}

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (s *Store) mac(text string) string {
	h := hmac.New(sha256.New, s.key)
	h.Write([]byte(text))
	return hex.EncodeToString(h.Sum(nil))
}

func openStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, dirty: make(chan struct{}, 1)}
	kf := filepath.Join(dir, "key")
	k, err := os.ReadFile(kf)
	if os.IsNotExist(err) {
		k = []byte(random(32))
		err = os.WriteFile(kf, k, 0o600)
	}
	if err != nil {
		return nil, err
	}
	s.key = k
	raw, err := os.ReadFile(filepath.Join(dir, "links.json"))
	if err == nil {
		err = json.Unmarshal(raw, &s.links)
	} else if os.IsNotExist(err) {
		err = nil
	}
	go func() {
		for range s.dirty {
			for wait := 40 * time.Millisecond; ; wait = min(wait*2, 2*time.Second) {
				if err := s.write(); err == nil {
					break
				} else if wait >= time.Second {
					log.Println("still cannot save:", err)
				}
				time.Sleep(wait)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}()
	return s, err
}

func (s *Store) write() error {
	s.mu.Lock()
	raw, err := json.MarshalIndent(s.links, "", " ")
	s.mu.Unlock()
	if err != nil {
		return err
	}
	f := filepath.Join(s.dir, "links.json")
	if err := os.WriteFile(f+".new", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(f+".new", f)
}

// change runs f with the links locked, then saves in the background.
func (s *Store) change(f func()) {
	s.mu.Lock()
	f()
	s.mu.Unlock()
	select {
	case s.dirty <- struct{}{}:
	default:
	}
}
func (s *Store) note(l *Link, what string) {
	s.change(func() { l.note(what) })
}
func (l *Link) note(what string) {
	l.Log = append(l.Log, entry{time.Now(), what})
	if len(l.Log) > 300 {
		l.Log = l.Log[len(l.Log)-300:]
	}
}

func (s *Store) find(ok func(*Link) bool) *Link {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.links {
		if ok(l) {
			return l
		}
	}
	return nil
}

func (s *Store) newCode(l *Link) string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))
	code := fmt.Sprintf("%06d", n)
	l.Code = s.mac("code" + l.ID + code)
	return code
}

// marks is the hidden pattern for one link: 1,024 squares, light or dark.
func (s *Store) marks(l *Link) string {
	var b strings.Builder
	for i := 0; b.Len() < 1024; i++ {
		raw, _ := hex.DecodeString(s.mac(fmt.Sprintf("mark%s%d", l.ID, i)))
		for _, x := range raw {
			fmt.Fprintf(&b, "%08b", x)
		}
	}
	return b.String()[:1024]
}

// fingerprint records exactly what was shared, before anyone saw it.
func fingerprint(root string) (hash string, list []string, err error) {
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n := d.Name(); p != root && (strings.HasPrefix(n, ".") || n == "node_modules") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || len(list) >= 3000 {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		list = append(list, hex.EncodeToString(h.Sum(nil))+"  "+filepath.ToSlash(rel))
		return nil
	})
	t := sha256.Sum256([]byte(strings.Join(list, "\n")))
	return hex.EncodeToString(t[:]), list, err
}
