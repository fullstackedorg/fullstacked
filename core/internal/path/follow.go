package path

import (
	"errors"
	"fullstackedorg/fullstacked/internal/process"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"strings"
)

// A symbolic link in a project may lead outside of it: a cloned repository
// brings the links it wants. ResolveWithContext only sees the path as written,
// so whoever opens a path for a context goes through here.

var errOutside = errors.New("it leads outside of the project")

// Follow is ResolveWithContext for a path to open, read or write: an error
// when its links lead outside of the context's directories.
func Follow(ctx *types.Context, paths ...string) (string, error) {
	resolved := ResolveWithContext(ctx, paths...)
	return resolved, CheckLinks(ctx, resolved)
}

// FollowParent is Follow for a path to remove or rename: when it is a link,
// the link itself is, not what it leads to.
func FollowParent(ctx *types.Context, paths ...string) (string, error) {
	resolved := ResolveWithContext(ctx, paths...)
	return resolved, CheckLinks(ctx, filepath.Dir(resolved))
}

// ReadsAbove tells whether ctx is the CLI itself, with the rights of the user
// who runs it, and not a project it runs nor an app.
func ReadsAbove(ctx *types.Context) bool {
	return ctx == nil || (ctx.Host && !process.Packaged)
}

// CheckLinks is an error when the links of a resolved path lead outside of the
// context's directories.
func CheckLinks(ctx *types.Context, resolved string) error {
	if ReadsAbove(ctx) || ctx.Directories.Root == "" {
		return nil
	}
	roots := directories(ctx)
	for _, dir := range roots {
		if !isUnder(dir, resolved) {
			continue
		}
		if !hasLink(dir, resolved) {
			return nil
		}
		real := followLinks(dir, resolved)
		for _, dir := range roots {
			if isUnder(realPath(dir), real) || isUnder(realPath(dir), realPath(real)) {
				return nil
			}
		}
		return outside(RelativeToRoot(ctx, resolved))
	}
	// above the root: nothing the context named
	return nil
}

// CheckInside is CheckLinks for an absolute path that a file of the project or
// a url names (the gitdir of a .git file, a local remote), which
// ResolveWithContext didn't clamp: an error also when the path itself is
// outside of the context's directories.
func CheckInside(ctx *types.Context, file string) error {
	if ReadsAbove(ctx) || ctx.Directories.Root == "" {
		return nil
	}
	file = filepath.Clean(file)
	roots := directories(ctx)
	for _, dir := range roots {
		if isUnder(dir, file) {
			return CheckLinks(ctx, file)
		}
	}
	// the same folder may have another name: /var is /private/var on a Mac,
	// and git writes the real one
	real := followAll(file)
	for _, dir := range roots {
		if isUnder(followAll(dir), real) {
			return nil
		}
	}
	return outside(file)
}

func outside(file string) error {
	return errors.New("Could not open \"" + filepath.ToSlash(file) + "\": " + errOutside.Error())
}

// directories are the folders of a context: its root, and its build directory
// when it is elsewhere. In the project, it is as untrusted as the rest of it.
func directories(ctx *types.Context) []string {
	root := filepath.Clean(ctx.Directories.Root)
	roots := []string{root}
	if build := ctx.Directories.Build; build != "" && !isUnder(root, build) {
		roots = append(roots, filepath.Clean(build))
	}
	return roots
}

func isUnder(dir string, file string) bool {
	rel, err := filepath.Rel(dir, file)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func realPath(file string) string {
	if real, err := filepath.EvalSymlinks(file); err == nil {
		return real
	}
	return file
}

func parts(file string) []string {
	return strings.FieldsFunc(file, func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) })
}

// whether there is a link on the way from dir to file
func hasLink(dir string, file string) bool {
	rel, _ := filepath.Rel(dir, file)
	for _, part := range parts(rel) {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil {
			return false // nothing further to follow
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// followAll is where an absolute path really is, every link on its way followed
func followAll(file string) string {
	return followLinks(filepath.VolumeName(file)+string(filepath.Separator), file)
}

// followLinks is where file, under dir, really is. Unlike
// filepath.EvalSymlinks, it goes on past what doesn't exist: writing to a link
// creates the file it leads to.
func followLinks(dir string, file string) string {
	rel, _ := filepath.Rel(dir, file)
	current, left := realPath(dir), parts(rel)
	for links := 0; len(left) > 0; {
		part := left[0]
		left = left[1:]
		if part == "." {
			continue
		}
		if part == ".." {
			current = filepath.Dir(current)
			continue
		}

		next := filepath.Join(current, part)
		target, err := os.Readlink(next)
		if err != nil { // not a link
			current = next
			continue
		}
		if links++; links > 255 {
			return next // a loop: the system refuses to open it
		}

		volume := filepath.VolumeName(target)
		target = target[len(volume):]
		if volume != "" || (target != "" && os.IsPathSeparator(target[0])) {
			if volume == "" {
				volume = filepath.VolumeName(current)
			}
			current = volume + string(filepath.Separator)
		}
		left = append(parts(target), left...)
	}
	return current
}
