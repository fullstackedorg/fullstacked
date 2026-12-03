package tunnel

import "syscall"

// Windows reports a reset as WSAECONNRESET, which errors.Is does not match
// with syscall.ECONNRESET
var resetErrnos = []error{syscall.ECONNRESET, syscall.WSAECONNRESET}
