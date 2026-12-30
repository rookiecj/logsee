//go:build linux || darwin

package main

import (
	"io"
	"os"
	"os/signal"

	"golang.org/x/sys/unix"
)

func interruptForegroundPipeline(input io.Reader, keyboard io.Reader) {
	stdin, piped := input.(*os.File)
	tty, interactive := keyboard.(*os.File)
	if !piped || !interactive {
		return
	}
	info, err := stdin.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return
	}
	group := unix.Getpgrp()
	parentGroup, err := unix.Getpgid(os.Getppid())
	if err != nil || group <= 1 || group == parentGroup || group == os.Getpid() {
		return
	}
	foreground, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)
	if err != nil || foreground != group {
		return
	}

	// The TUI and stdin have finished. Interrupt the dedicated foreground job,
	// as the terminal would for Ctrl+C, and keep our own exit status.
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)
	_ = unix.Kill(-group, unix.SIGINT)
}
