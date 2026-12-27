package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"sync"
	"time"
)

const Terms = "I will not copy, record or rebuild this work, by hand or with AI. My visit is logged, my device signs this, and every screen carries my name."

// What the device signs. The nonce is ours and used once, so an old signature can't be replayed.
func acceptText(link, work, email, viewer, nonce string) string {
	return fmt.Sprintf("glass-link v1 accept\nterms: %s\nlink: %s\nwork: %s\nemail: %s\nviewer: %s\nnonce: %s", Terms, link, work, email, viewer, nonce)
}
func openText(link, nonce string) string {
	return fmt.Sprintf("glass-link v1 open\nlink: %s\nnonce: %s", link, nonce)
}

// checkSig verifies a P-256 signature (r and s, 32 bytes each) made by the device's key.
func checkSig(key, text, sig string) error {
	k, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil {
		return errors.New("bad key")
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), k)
	if err != nil {
		return errors.New("bad key")
	}
	s, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || len(s) != 64 {
		return errors.New("bad signature")
	}
	h := sha256.Sum256([]byte(text))
	if !ecdsa.Verify(pub, h[:], new(big.Int).SetBytes(s[:32]), new(big.Int).SetBytes(s[32:])) {
		return errors.New("the signature does not match")
	}
	return nil
}

// The signed text names the exact work (the fingerprint of the files), so it can't be swapped later.
// Evidence can be checked by anyone with `glasslink verify file.json`, without this server or its secrets.
type Evidence struct {
	Text, Key, Signature string
	Received             time.Time
	Address, Browser     string
}

func verifyFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var e Evidence
	if err := json.Unmarshal(raw, &e); err != nil {
		return err
	}
	return checkSig(e.Key, e.Text, e.Signature)
}

// Challenges are random, belong to one link, last two minutes and work once.
type Challenges struct {
	mu sync.Mutex
	m  map[string]challenge
}
type challenge struct {
	link string
	till time.Time
}

func (c *Challenges) give(link string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	now, mine, oldest := time.Now(), 0, ""
	for n, x := range c.m {
		if now.After(x.till) {
			delete(c.m, n)
		} else if x.link == link {
			mine++
			if oldest == "" || x.till.Before(c.m[oldest].till) {
				oldest = n
			}
		}
	}
	if mine >= 20 {
		delete(c.m, oldest)
	}
	n := random(18)
	c.m[n] = challenge{link, now.Add(2 * time.Minute)}
	return n
}
func (c *Challenges) take(link, n string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	x, ok := c.m[n]
	if !ok || x.link != link {
		return false
	}
	delete(c.m, n)
	return time.Now().Before(x.till)
}
