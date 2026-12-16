package main

import (
	"errors"
	"path/filepath"
	"strings"
)

func commandJudge(t Tool, argv []string) error {
	n := 0
	if len(argv) > 256 {
		return errors.New("argv exceeds 256 entries")
	}
	for _, a := range argv {
		n += len(a) + 1
		if n > 65536 || strings.ContainsRune(a, 0) {
			return errors.New("invalid or oversized argv")
		}
	}
	command := strings.ToLower(filepath.Base(t.Command))
	command = strings.TrimSuffix(command, ".exe")
	switch command {
	case "sh", "bash", "dash", "ash":
		// Only POSIX -c with exact literal command allowlist is supported. Do not
		// execute source files, interactive shell, startup flags or other dialects.
		if len(argv) != 2 || argv[0] != "-c" {
			return errors.New("only explicit POSIX shell -c subset supported")
		}
		return judgeShell(argv[1], t.ShellAllow)
	case "sh1", "bash-static", "rbash", "rsh", "yash", "mksh", "pdksh", "ksh93", "csh", "tcsh", "nu", "xonsh", "toybox", "zsh", "fish", "ksh", "pwsh", "powershell", "cmd", "busybox":
		return errors.New("shell dialect or multiplexer not supported by deterministic judge")
	}
	if len(t.ShellAllow) > 0 {
		return errors.New("explicit shell allowlist requires a supported POSIX shell")
	}
	return nil
}
