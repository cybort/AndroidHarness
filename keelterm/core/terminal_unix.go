//go:build linux || darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

type unixTerminal struct {
	*os.File
	cmd  *exec.Cmd
	once sync.Once
}

func ioctl(fd uintptr, op uintptr, p unsafe.Pointer) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, op, uintptr(p))
	if e != 0 {
		return e
	}
	return nil
}
func newTerminal(cwd, shell string, cols, rows uint16) (terminalProcess, error) {
	m, e := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			m.Close()
		}
	}()
	var path string
	if runtime.GOOS == "darwin" {
		if e = ioctl(m.Fd(), 0x20007454, nil); e != nil {
			return nil, e
		}
		if e = ioctl(m.Fd(), 0x20007452, nil); e != nil {
			return nil, e
		}
		var b [128]byte
		if e = ioctl(m.Fd(), 0x40807453, unsafe.Pointer(&b[0])); e != nil {
			return nil, e
		}
		n := 0
		for n < len(b) && b[n] != 0 {
			n++
		}
		if n == 0 || n == len(b) {
			return nil, fmt.Errorf("invalid PTY path")
		}
		path = string(b[:n])
	} else {
		var n uint32
		var unlock int32
		if e = ioctl(m.Fd(), 0x80045430, unsafe.Pointer(&n)); e != nil {
			return nil, e
		}
		if e = ioctl(m.Fd(), 0x40045431, unsafe.Pointer(&unlock)); e != nil {
			return nil, e
		}
		path = fmt.Sprintf("/dev/pts/%d", n)
	}
	s, e := os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
	if e != nil {
		return nil, e
	}
	defer s.Close()
	cmd := exec.Command(shell)
	cmd.Dir = cwd
	cmd.Env = append(cleanEnv(), "TERM=xterm-256color")
	cmd.Stdin = s
	cmd.Stdout = s
	cmd.Stderr = s
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	t := &unixTerminal{File: m, cmd: cmd}
	if e = t.Resize(cols, rows); e != nil {
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		return nil, e
	}
	ok = true
	return t, nil
}
func (t *unixTerminal) Resize(cols, rows uint16) error {
	v := [4]uint16{rows, cols, 0, 0}
	op := uintptr(0x5414)
	if runtime.GOOS == "darwin" {
		op = 0x80087467
	}
	return ioctl(t.Fd(), op, unsafe.Pointer(&v))
}
func (t *unixTerminal) Wait() error { return t.cmd.Wait() }
func (t *unixTerminal) Close() error {
	t.once.Do(func() {
		if t.cmd.Process != nil {
			_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGHUP)
			_ = t.cmd.Process.Kill()
		}
		_ = t.File.Close()
	})
	return nil
}
