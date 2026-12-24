package path

import (
	"errors"
	"fullstackedorg/fullstacked/internal/process"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A symbolic link in a project may lead outside of it: a cloned repository
// brings the links it wants, and a project makes some while it runs, even in
// place of a folder it runs as another project. ResolveWithContext only sees
// the path as written, so whoever opens a path for a context goes through here.

var errOutside = errors.New("it leads outside of the project")

// Follow is ResolveWithContext for a path to open, read or write: an error
// when its links lead outside of the context's directories.
func Follow(ctx *types.Context, paths ...string) (string, error) {
	resolved := ResolveWithContext(ctx, paths...)
	return resolved, CheckInside(ctx, resolved)
}

// FollowParent is Follow for a path to remove or rename: when it is a link,
// the link itself is, not what it leads to.
func FollowParent(ctx *types.Context, paths ...string) (string, error) {
	resolved := ResolveWithContext(ctx, paths...)
	return resolved, CheckParentInside(ctx, resolved)
}

// Real is where a path of ctx really is, every link on its way followed: a path
// of ctx too, so an error when it leads outside of the root.
func Real(ctx *types.Context, paths ...string) (string, error) {
	resolved, err := Follow(ctx, paths...)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(resolved)
	if err != nil || ctx == nil || ctx.Directories.Root == "" {
		return real, err
	}
	root := realPath(ctx.Directories.Root)
	if !isUnder(root, real) {
		return "", errors.New("Could not open \"" + filepath.Join(paths...) + "\": " + errOutside.Error())
	}
	rel, err := filepath.Rel(root, real)
	return filepath.Join(string(filepath.Separator), rel), err
}

// ReadsAbove tells whether ctx is the CLI itself, with the rights of the user
// who runs it, and not a project it runs nor an app.
func ReadsAbove(ctx *types.Context) bool {
	return ctx == nil || (ctx.Host && !process.Packaged)
}

// CheckInside is an error when an absolute path, its links followed, is not in
// the directories of the context, where they were when it started: a link put
// in place of one of them, or of a folder above, leads outside too.
func CheckInside(ctx *types.Context, file string) error {
	if ReadsAbove(ctx) || ctx.Directories.Root == "" {
		return nil
	}
	places := ctx.Directories.Places
	if places == nil { // a context that didn't start (NewDirectories)
		places = placesOf(ctx.Directories.Root, ctx.Directories.Build)
	}
	place := followLinks(file)
	// the same folder may have two names on Windows, a short and a long one
	if isUnderOne(places, place) || isUnderOne(places, realPath(place)) {
		return nil
	}
	if isUnder(ctx.Directories.Root, file) {
		file = RelativeToRoot(ctx, file)
	}
	return errors.New("Could not open \"" + filepath.ToSlash(file) + "\": " + errOutside.Error())
}

// CheckParentInside is CheckInside for what acts on a link itself.
func CheckParentInside(ctx *types.Context, file string) error {
	return CheckInside(ctx, filepath.Dir(file))
}

// NewDirectories are the directories of a context that starts in root.
func NewDirectories(root string, build string) types.ContextDirectories {
	if root == build {
		build = filepath.Join(root, "out")
	}
	return types.ContextDirectories{Root: root, Build: build, Places: placesOf(root, build)}
}

// DirectoriesInside is NewDirectories for a root that ctx names, an error when
// it is not in the directories of ctx. What was checked is what the new context
// keeps: swapping root for a link meanwhile changes nothing.
func DirectoriesInside(ctx *types.Context, root string) (types.ContextDirectories, error) {
	directories := NewDirectories(root, root)
	if err := CheckInside(ctx, root); err != nil {
		return directories, err
	}
	for _, place := range directories.Places {
		if err := CheckInside(ctx, place); err != nil {
			return directories, err
		}
	}
	return directories, nil
}

// placesOf is where a root and its build directory really are. The build
// directory only counts when it is elsewhere: in the project, it is as
// untrusted as the rest of it.
func placesOf(root string, build string) []string {
	place := followLinks(root)
	places := []string{place}
	if real := realPath(place); real != place {
		places = append(places, real)
	}
	if build != "" && !isUnder(root, build) {
		places = append(places, placesOf(build, "")...)
	}
	return places
}

func isUnder(dir string, file string) bool {
	rel, err := filepath.Rel(dir, file)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isUnderOne(dirs []string, file string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return isUnder(dir, file) })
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

// followLinks is where file really is, every link on its way followed. Unlike
// filepath.EvalSymlinks, it goes on past what doesn't exist: writing to a link
// creates the file it leads to.
func followLinks(file string) string {
	if absolute, err := filepath.Abs(file); err == nil {
		file = absolute
	}
	volume := filepath.VolumeName(file)
	current, left := volume+string(filepath.Separator), parts(file[len(volume):])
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
		target, isLink := readLink(next)
		if !isLink {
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

// readLink is os.Readlink for a path that is rarely a link: on Windows it
// opens the file, which Lstat doesn't. A junction is irregular there, unless
// winsymlink=0 (core/go.mod).
func readLink(file string) (string, bool) {
	info, err := os.Lstat(file)
	if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return "", false
	}
	target, err := os.Readlink(file)
	return target, err == nil
}
