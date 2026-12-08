//go:build linux && (androidbridge || !android)

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

func safDescriptor(ctx context.Context, fd int, op, value string) (string, error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return "", err
	}
	mode := st.Mode & syscall.S_IFMT
	if mode != syscall.S_IFREG && mode != syscall.S_IFIFO && mode != syscall.S_IFSOCK {
		return "", errors.New("provider returned an unsupported descriptor")
	}
	r, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_DUPFD_CLOEXEC, 0)
	if errno != 0 {
		return "", errno
	}
	dup := int(r)
	stream := mode != syscall.S_IFREG
	if stream {
		flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(dup), syscall.F_GETFL, 0)
		if errno != 0 {
			syscall.Close(dup)
			return "", errno
		}
		if flags&syscall.O_NONBLOCK == 0 {
			if err := syscall.SetNonblock(dup, true); err != nil {
				syscall.Close(dup)
				return "", err
			}
			defer syscall.SetNonblock(fd, false)
		}
	}
	f := os.NewFile(uintptr(dup), "saf-document")
	if f == nil {
		syscall.Close(dup)
		return "", errors.New("invalid provider descriptor")
	}
	defer f.Close()
	if stream {
		if deadline, ok := ctx.Deadline(); ok {
			if err := f.SetDeadline(deadline); err != nil {
				return "", err
			}
		}
		stop := context.AfterFunc(ctx, func() { _ = f.SetDeadline(time.Now()) })
		defer stop()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if op == "workspace_create" {
		n, err := io.WriteString(f, value)
		if err != nil {
			return fmt.Sprintf("wrote %d bytes before failure", n), err
		}
		if n != len(value) {
			return fmt.Sprintf("wrote %d bytes before failure", n), io.ErrShortWrite
		}
		if !stream {
			if err = f.Sync(); err != nil {
				return "created file; sync failed", err
			}
		}
		return fmt.Sprintf("created %d bytes", n), nil
	}
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return "", err
	}
	if len(data) > 65536 {
		return "", errors.New("file exceeds 64 KiB")
	}
	return string(data), ctx.Err()
}
