//go:build ios || android || !(unix || windows)

package process

import (
	"os"
	"testing"
)

// phones and tablets start no process: Available and Start say so
func TestUnavailable(t *testing.T) {
	if err := Available(); err != ErrUnavailable {
		t.Fatalf("available: %v, want unavailable", err)
	}
	if _, err := Start(Spec{Path: os.Args[0], Dir: t.TempDir()}); err != ErrUnavailable {
		t.Fatalf("start: %v, want unavailable", err)
	}
}
