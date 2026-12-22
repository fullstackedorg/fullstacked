//go:build darwin && !ios

package process

import "golang.org/x/sys/unix"

// parentsOf maps every process to its parent
func parentsOf() map[int]int {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	parents := make(map[int]int, len(procs))
	for _, p := range procs {
		parents[int(p.Proc.P_pid)] = int(p.Eproc.Ppid)
	}
	return parents
}
