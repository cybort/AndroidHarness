//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

type visualJobBasic struct {
	ProcessTime, JobTime int64
	Flags                uint32
	Min, Max             uintptr
	Active               uint32
	Affinity             uintptr
	Priority, Scheduling uint32
}
type visualJobLimits struct {
	Basic                                          visualJobBasic
	IO                                             [6]uint64
	ProcessMemory, JobMemory, PeakProcess, PeakJob uintptr
}

func configureVisualPeer(cmd *exec.Cmd) {}
func bindVisualPeer(cmd *exec.Cmd) (kill, reap func(), err error) {
	dll := syscall.NewLazyDLL("kernel32.dll")
	create := dll.NewProc("CreateJobObjectW")
	set := dll.NewProc("SetInformationJobObject")
	assign := dll.NewProc("AssignProcessToJobObject")
	job, _, e := create.Call(0, 0)
	if job == 0 {
		return nil, nil, fmt.Errorf("create visual MCP process job: %w", e)
	}
	var once sync.Once
	closeJob := func() { once.Do(func() { _ = syscall.CloseHandle(syscall.Handle(job)) }) }
	info := visualJobLimits{}
	info.Basic.Flags = 0x2000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	r, _, e := set.Call(job, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		closeJob()
		return nil, nil, fmt.Errorf("configure visual MCP process job: %w", e)
	}
	proc, e := syscall.OpenProcess(0x0100|0x0001, false, uint32(cmd.Process.Pid))
	if e != nil {
		closeJob()
		return nil, nil, e
	}
	r, _, e = assign.Call(job, uintptr(proc))
	_ = syscall.CloseHandle(proc)
	if r == 0 {
		closeJob()
		return nil, nil, fmt.Errorf("bind visual MCP process job: %w", e)
	}
	return closeJob, closeJob, nil
}
