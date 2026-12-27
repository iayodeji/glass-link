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
