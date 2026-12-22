//go:build unix && !ios && !android && !darwin && !linux

package process

// no process table walk here: the group kill only
func parentsOf() map[int]int {
	return nil
}
