package fullstacked

import (
	"errors"
	"io"

	"github.com/microsoft/TypeScript/tsc/internal/fswatch"
)

// PathChange is a path of a watched folder, absolute: written or created, or
// deleted.
type PathChange struct {
	Path    string
	Deleted bool
}

var (
	// ErrMissedChanges comes with a watch that goes on, after more changes than
	// the system keeps.
	ErrMissedChanges = errors.New("some changes were missed")
	// ErrWatchEnded comes with a watch that reports nothing more.
	ErrWatchEnded = errors.New("the watch ended")
)

// WatchFolder calls changed with what changes in a folder and the ones in it,
// a few milliseconds of changes at a time, never twice at once. It is an error
// where the system can't tell (iOS, a network drive).
func WatchFolder(folder string, changed func([]PathChange, error)) (io.Closer, error) {
	return fswatch.Default().WatchDirectory(folder, func(events []fswatch.Event, err error) {
		if errors.Is(err, fswatch.ErrOverflow) {
			err = ErrMissedChanges
		} else if err != nil {
			err = ErrWatchEnded
		}
		changes := make([]PathChange, len(events))
		for i, event := range events {
			changes[i] = PathChange{Path: event.Path, Deleted: event.Kind == fswatch.EventDelete}
		}
		changed(changes, err)
	}, fswatch.WithRecursive())
}
