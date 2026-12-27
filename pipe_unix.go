//go:build !windows

package main

import (
	"os"
	"os/exec"
	"time"
)

// The browser is driven over private pipes (files 3 and 4), never a port, so no other program can reach its controls.
func startPiped(bin string, args []string) (*exec.Cmd, *os.File, *os.File, error) {
	childIn, w, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	r, childOut, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	cmd := exec.Command(bin, append([]string{"--remote-debugging-pipe"}, args...)...)
	cmd.ExtraFiles = []*os.File{childIn, childOut}
	cmd.Stderr = &tail{}
	cmd.WaitDelay = time.Second // helpers can outlive the browser; don't wait for them
	err = cmd.Start()
	childIn.Close()
	childOut.Close()
	return cmd, w, r, err
}
