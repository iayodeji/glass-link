package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// The browser is driven over private pipes, never a port, so no other program can reach its controls.
func startPiped(bin string, args []string) (*exec.Cmd, *os.File, *os.File, error) {
	childIn, w, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	r, childOut, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	in, out := syscall.Handle(childIn.Fd()), syscall.Handle(childOut.Fd())
	for _, h := range []syscall.Handle{in, out} {
		if err := syscall.SetHandleInformation(h, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
			return nil, nil, nil, err
		}
	}
	cmd := exec.Command(bin, append([]string{"--remote-debugging-pipe", fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", in, out)}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, AdditionalInheritedHandles: []syscall.Handle{in, out}}
	cmd.Stderr = &tail{}
	cmd.WaitDelay = time.Second // helpers can outlive the browser; don't wait for them
	err = cmd.Start()
	childIn.Close()
	childOut.Close()
	return cmd, w, r, err
}
