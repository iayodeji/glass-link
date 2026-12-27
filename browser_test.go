package main

import (
	"strings"
	"testing"
)

// At least one installed browser must work, and any that does not must say why.
func TestBrowsers(t *testing.T) {
	list, works := browsers(), 0
	if len(list) == 0 {
		t.Skip("no browser installed")
	}
	for _, bin := range list {
		b, err := launch(bin)
		if err != nil {
			t.Log(err)
			if _, said, _ := strings.Cut(err.Error(), "It said: "); said == "" {
				t.Errorf("%s failed without a reason", bin)
			}
			continue
		}
		if _, err := b.page(); err != nil {
			t.Errorf("%s started but could not open a page: %v", bin, err)
		} else {
			t.Log(bin, "works")
			works++
		}
		b.stop()
	}
	if works == 0 {
		t.Fatal("no installed browser works")
	}
}

func TestKeepsTheFatalLine(t *testing.T) {
	var said tail
	said.Write([]byte("noise\n[1:1:FATAL:host.cc(9)] No usable sandbox!\n"))
	for i := 0; i < 200; i++ {
		said.Write([]byte("#1 0x55a4 base::debug::StackTrace()\n"))
	}
	if got := said.String(); got != "[1:1:FATAL:host.cc(9)] No usable sandbox!" {
		t.Fatalf("buried the reason: %q", got)
	}
}
