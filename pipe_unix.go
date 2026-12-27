//go:build !windows

package main

import (
	"log"
	"os"
	"os/exec"
	"syscall"
	"time"
)

var keepGoMode bool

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
	if os.Getenv("GLASS_DEBUG") != "" {
		log.Println("pipe set to not wait, before starting:", notWaiting(childIn))
	}
	// Go opens pipes in "don't wait" mode. Chromium reads an empty pipe in that mode as "they hung up" and quits.
	for _, f := range cmd.ExtraFiles {
		if keepGoMode {
			break
		}
		if err := syscall.SetNonblock(int(f.Fd()), false); err != nil {
			return nil, nil, nil, err
		}
	}
	cmd.Stderr = &tail{}
	cmd.WaitDelay = time.Second // helpers can outlive the browser; don't wait for them
	err = cmd.Start()
	childIn.Close()
	childOut.Close()
	return cmd, w, r, err
}

func notWaiting(f *os.File) (yes bool) {
	c, err := f.SyscallConn()
	if err == nil {
		c.Control(func(fd uintptr) {
			flags, _, _ := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0)
			yes = flags&syscall.O_NONBLOCK != 0
		})
	}
	return
}
