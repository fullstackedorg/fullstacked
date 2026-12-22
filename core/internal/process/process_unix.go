//go:build unix && !ios && !android

package process

import (
	"os/exec"
	"sync"
	"syscall"
)

const supported = true
const caseInsensitiveEnv = false

// the program leads a process group of its own, which its children join
func prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// The program's group, and every descendant seen while it ran: a child that
// starts a group or a session of its own (Node's detached, setsid) leaves the
// group but stays a descendant, until its parent exits and it is reparented.
type tree struct {
	pgid int

	mutex sync.Mutex
	seen  map[int]bool
}

func attach(cmd *exec.Cmd) (*tree, error) {
	return &tree{pgid: cmd.Process.Pid, seen: map[int]bool{}}, nil
}

func (t *tree) terminate(force bool) {
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}

	t.mutex.Lock()
	for _, pid := range descendants(t.pgid) {
		t.seen[pid] = true
	}
	pids := make([]int, 0, len(t.seen))
	for pid := range t.seen {
		pids = append(pids, pid)
	}
	t.mutex.Unlock()

	syscall.Kill(-t.pgid, signal)
	for _, pid := range pids {
		syscall.Kill(pid, signal)
	}
}

func (t *tree) release() {}

// descendants lists the processes under pid, from a snapshot of the process
// table (parentsOf, per system)
func descendants(pid int) []int {
	children := map[int][]int{}
	for child, parent := range parentsOf() {
		children[parent] = append(children[parent], child)
	}
	found := []int{}
	queue := []int{pid}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, child := range children[next] {
			found = append(found, child)
			queue = append(queue, child)
		}
	}
	return found
}
