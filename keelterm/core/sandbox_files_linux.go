//go:build linux && !android && wazero

// Android also matches the linux build tag, but its app seccomp policy may
// terminate the process on openat2 rather than return an error.
package main

import (
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
)

func openWorkspace(root string) (int, string, error) {
	fd, e := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if e != nil {
		return -1, "", e
	}
	var st unix.Stat_t
	if e = unix.Fstat(fd, &st); e != nil {
		unix.Close(fd)
		return -1, "", e
	}
	return fd, fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
}
func workspaceRootID(root string) (string, error) {
	fd, id, e := openWorkspace(root)
	if e == nil {
		unix.Close(fd)
	}
	return id, e
}
func fileBrokerAvailable() bool {
	fd, _, e := openWorkspace("/")
	if e == nil {
		unix.Close(fd)
	}
	return e == nil
}
func sandboxFile(root, rootID, path, op, content string) (string, error) {
	fd, id, e := openWorkspace(root)
	if e != nil {
		return "", e
	}
	defer unix.Close(fd)
	if id != rootID {
		return "", errors.New("workspace root replaced")
	}
	flags := uint64(unix.O_PATH | unix.O_CLOEXEC)
	mode := uint64(0)
	if op == "workspace_create" {
		flags = unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL | unix.O_CLOEXEC
		mode = 0600
	}
	child, e := unix.Openat2(fd, path, &unix.OpenHow{Flags: flags, Mode: mode, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV})
	if e != nil {
		return "", e
	}
	defer unix.Close(child)
	var st unix.Stat_t
	if e = unix.Fstat(child, &st); e != nil {
		return "", e
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return "", errors.New("only regular single-link files allowed")
	}
	if op == "workspace_create" {
		n, e := unix.Write(child, []byte(content))
		if e == nil && n != len(content) {
			e = io.ErrShortWrite
		}
		if e != nil {
			return fmt.Sprintf("wrote %d bytes before failure", n), e
		}
		if e = unix.Fsync(child); e != nil {
			return "created file; sync failed", e
		}
		return fmt.Sprintf("created %d bytes", n), nil
	}
	// Reopen only the already-pinned regular descriptor; do not resolve user path again.
	r, e := os.Open(fmt.Sprintf("/proc/self/fd/%d", child))
	if e != nil {
		return "", e
	}
	defer r.Close()
	b, e := io.ReadAll(io.LimitReader(r, 65537))
	if e != nil {
		return "", e
	}
	if len(b) > 65536 {
		return "", errors.New("file exceeds 64 KiB")
	}
	return string(b), nil
}
