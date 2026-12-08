package main

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var createPC = kernel.NewProc("CreatePseudoConsole")
var resizePC = kernel.NewProc("ResizePseudoConsole")
var closePC = kernel.NewProc("ClosePseudoConsole")
var initAttrs = kernel.NewProc("InitializeProcThreadAttributeList")
var updateAttrs = kernel.NewProc("UpdateProcThreadAttribute")
var delAttrs = kernel.NewProc("DeleteProcThreadAttributeList")

type startInfoEx struct {
	syscall.StartupInfo
	attrs uintptr
}
type winTerminal struct {
	in, out *os.File
	proc    syscall.Handle
	pc      uintptr
	once    sync.Once
	done    chan struct{}
	err     error
	mu      sync.Mutex
}

func coord(c, r uint16) uintptr { return uintptr(uint32(c) | uint32(r)<<16) }
func newTerminal(cwd, shell string, cols, rows uint16) (terminalProcess, error) {
	if e := createPC.Find(); e != nil {
		return nil, fmt.Errorf("ConPTY requires Windows 10 1809 or later: %w", e)
	}
	var inR, inW, outR, outW syscall.Handle
	if e := syscall.CreatePipe(&inR, &inW, nil, 0); e != nil {
		return nil, e
	}
	if e := syscall.CreatePipe(&outR, &outW, nil, 0); e != nil {
		syscall.CloseHandle(inR)
		syscall.CloseHandle(inW)
		return nil, e
	}
	var pc uintptr
	hr, _, _ := createPC.Call(coord(cols, rows), uintptr(inR), uintptr(outW), 0, uintptr(unsafe.Pointer(&pc)))
	syscall.CloseHandle(inR)
	syscall.CloseHandle(outW)
	if int32(hr) < 0 {
		syscall.CloseHandle(inW)
		syscall.CloseHandle(outR)
		return nil, fmt.Errorf("CreatePseudoConsole HRESULT %#x", hr)
	}
	ok := false
	defer func() {
		if !ok {
			syscall.CloseHandle(inW)
			syscall.CloseHandle(outR)
			closePC.Call(pc)
		}
	}()
	var size uintptr
	initAttrs.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 {
		return nil, fmt.Errorf("ConPTY attribute size unavailable")
	}
	buf := make([]byte, size)
	ptr := uintptr(unsafe.Pointer(&buf[0]))
	r, _, e := initAttrs.Call(ptr, 1, 0, uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return nil, e
	}
	defer delAttrs.Call(ptr)
	r, _, e = updateAttrs.Call(ptr, 0, 0x00020016, pc, unsafe.Sizeof(pc), 0, 0)
	if r == 0 {
		return nil, e
	}
	si := startInfoEx{attrs: ptr}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	cmdline, e := syscall.UTF16FromString(syscall.EscapeArg(shell))
	if e != nil {
		return nil, e
	}
	dir, e := syscall.UTF16PtrFromString(cwd)
	if e != nil {
		return nil, e
	}
	e = syscall.CreateProcess(nil, &cmdline[0], nil, nil, false, 0x00080000, nil, dir, &si.StartupInfo, &pi)
	runtime.KeepAlive(buf)
	if e != nil {
		return nil, e
	}
	syscall.CloseHandle(pi.Thread)
	t := &winTerminal{in: os.NewFile(uintptr(inW), "conpty-in"), out: os.NewFile(uintptr(outR), "conpty-out"), proc: pi.Process, pc: pc, done: make(chan struct{})}
	ok = true
	go func() {
		_, e := syscall.WaitForSingleObject(t.proc, syscall.INFINITE)
		var code uint32
		if e == nil {
			e = syscall.GetExitCodeProcess(t.proc, &code)
		}
		if e == nil && code != 0 {
			e = fmt.Errorf("exit code %d", code)
		}
		t.mu.Lock()
		t.err = e
		syscall.CloseHandle(t.proc)
		t.proc = 0
		t.mu.Unlock()
		_ = t.in.Close()
		t.mu.Lock()
		p := t.pc
		t.pc = 0
		t.mu.Unlock()
		if p != 0 {
			closePC.Call(p)
		}
		close(t.done)
	}()
	return t, nil
}
func (t *winTerminal) Read(b []byte) (int, error)  { return t.out.Read(b) }
func (t *winTerminal) Write(b []byte) (int, error) { return t.in.Write(b) }
func (t *winTerminal) Resize(c, r uint16) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pc == 0 {
		return fmt.Errorf("terminal closed")
	}
	hr, _, _ := resizePC.Call(t.pc, coord(c, r))
	if int32(hr) < 0 {
		return fmt.Errorf("ResizePseudoConsole HRESULT %#x", hr)
	}
	return nil
}
func (t *winTerminal) Wait() error { <-t.done; return t.err }
func (t *winTerminal) Close() error {
	t.once.Do(func() {
		t.mu.Lock()
		if t.proc != 0 {
			_ = syscall.TerminateProcess(t.proc, 1)
		}
		t.mu.Unlock()
		_ = t.in.Close()
		_ = t.out.Close()
	})
	return nil
}
