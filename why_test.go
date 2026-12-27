//go:build linux

package main

import (
	"os"
	"testing"
	"time"
)

// Temporary: tells apart "wrong browser" from "wrong pipe mode".
func TestWhy(t *testing.T) {
	for _, bin := range []string{"/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/chromium-browser"} {
		if _, err := os.Stat(bin); err != nil {
			continue
		}
		for _, keep := range []bool{true, false} {
			t.Setenv("GLASS_BROWSER", bin)
			keepGoMode = keep
			at := time.Now()
			b, err := startBrowser()
			t.Logf("%s | left in Go's mode: %v | took %v | result: %v", bin, keep, time.Since(at).Round(time.Millisecond), err)
			if err == nil {
				p, err := b.page()
				t.Logf("   opens a page: %v (error: %v)", p != nil, err)
				b.stop()
			}
			time.Sleep(1300 * time.Millisecond)
		}
	}
	keepGoMode = false
}
