//go:build unix && !ios && !android

package process

import (
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

func ignoreTerm() {
	signal.Ignore(syscall.SIGTERM)
}

// alive tells whether pid still runs (a zombie, exited but not reaped by its
// parent, counts as gone)
func alive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	return !zombie(pid)
}

func zombie(pid int) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}
