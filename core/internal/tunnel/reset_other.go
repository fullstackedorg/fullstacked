//go:build !windows

package tunnel

import "syscall"

var resetErrnos = []error{syscall.ECONNRESET}
