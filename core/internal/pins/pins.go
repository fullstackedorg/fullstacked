// Package pins is the Pins module: the projects pinned on this device. A pin
// is an open link (fullstacked:///open/<project>?<params>, or run/ for a
// project that runs as built) with a name and an
// icon, which the host wraps in the OS's own launcher (a home screen
// shortcut, a desktop shortcut, a launcher app, a desktop entry). An open
// link to a pinned project runs without asking, see docs/api/pin.md.
//
// The pinned list is kept by the core, not in a project: the shell and the
// cloud client (whichever runs in context 0) read the same list. It lives in
// the projects root, the root the host starts with:
//
//	<projects>/.git/fullstacked/pins/<key>/pin.json
//	<projects>/.git/fullstacked/pins/<key>/icon-<size>.png, icon.ico, …
//
// A pin is its link: a project has one pin per query, so one project can have
// several (FullStacked Cloud under each of the user's authorities). Pinning
// the same link again replaces its pin.
//
// A context pins, unpins and sees only the projects in its root or under
// it, like run.
package pins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type PinsFn = uint8

const (
	// pin a project (link, name?, icon PNG bytes)
	Add PinsFn = 0
	// unpin a project (link or project)
	Remove PinsFn = 1
	// the pins the caller sees
	List PinsFn = 2
	// read an open link: its project, where it is for the caller, its pin
	Resolve PinsFn = 3
)

type Pin struct {
	// the pin's folder, stable for its link (project and query): hosts name
	// their launcher after it (Android shortcut id, the .desktop file)
	Key string `json:"key"`
	// relative to the projects root, as in the link
	Project string `json:"project"`
	// relative to the root of the context that asks ("/demo"), for run
	Directory string `json:"directory"`
	Link      string `json:"link"`
	Name      string `json:"name"`
	Icons     Icons  `json:"icons"`
	// unix milliseconds
	Updated int64 `json:"updated"`
}

// Resolved is an open link as a context sees it (Pins.Resolve)
type Resolved struct {
	// how the link starts its project: ActionOpen (build and run) or
	// ActionRun (run as built)
	Action  string `json:"action"`
	Project string `json:"project"`
	Query   string `json:"query"`
	// relative to the caller's root ("/demo"), "" when the project is not
	// in the caller's root
	Directory string `json:"directory"`
	// the project's directory exists
	Exists bool `json:"exists"`
	// the link's pin on this device, else a pin of its project (params
	// edited in an OS shortcut), null if the project has none
	Pin *Pin `json:"pin"`
}

var mutex sync.Mutex

const MaxNameLength = 100

func pinsDir() (string, error) {
	if store.HostRoot == "" {
		return "", errors.New("pins need the app's projects root")
	}
	return filepath.Join(store.HostRoot, ".git", "fullstacked", "pins"), nil
}

var unsafeKeyChars = regexp.MustCompile(`[^a-z0-9]+`)

// keyOf names the folder of a project's pin: readable, and unique by a hash
// of the project
func keyOf(project string) string {
	sum := sha256.Sum256([]byte(project))
	slug := strings.Trim(unsafeKeyChars.ReplaceAllString(strings.ToLower(project), "-"), "-")
	if len(slug) > 40 {
		slug = slug[:40]
	}
	if slug == "" {
		slug = "project"
	}
	return slug + "-" + hex.EncodeToString(sum[:4])
}

// keyFor names the folder of a link's pin: the project's key without a query,
// as a project had one pin before, else a key of the project and its query,
// its params in any order
func keyFor(project string, query string) string {
	query = normalizeQuery(query)
	if query == "" {
		return keyOf(project)
	}
	return keyOf(project + "?" + query)
}

func normalizeQuery(query string) string {
	values, err := url.ParseQuery(query)
	if err != nil {
		return query
	}
	return values.Encode()
}

// projectPins are the pins of project, the one without a query first, then
// the latest. Called with mutex held
func projectPins(project string) []*Pin {
	root, err := pinsDir()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	pins := []*Pin{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		pin, err := readPin(filepath.Join(root, entry.Name()))
		if err == nil && pin.Project == project {
			pins = append(pins, pin)
		}
	}
	sort.SliceStable(pins, func(i, j int) bool {
		iDefault, jDefault := pinQuery(pins[i]) == "", pinQuery(pins[j]) == ""
		if iDefault != jDefault {
			return iDefault
		}
		return pins[i].Updated > pins[j].Updated
	})
	return pins
}

func pinQuery(pin *Pin) string {
	parsed, err := ParseOpenLink(pin.Link)
	if err != nil {
		return ""
	}
	return normalizeQuery(parsed.Query)
}

// directoryFor is project's directory relative to caller's root, false when
// it is not in caller's root or under it
func directoryFor(caller *types.Context, project string) (string, bool) {
	abs := filepath.Join(store.HostRoot, filepath.FromSlash(project))
	rel, err := filepath.Rel(filepath.Clean(caller.Directories.Root), abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	if rel == "." {
		return "/", true
	}
	return "/" + filepath.ToSlash(rel), true
}

func readPin(dir string) (*Pin, error) {
	data, err := os.ReadFile(filepath.Join(dir, "pin.json"))
	if err != nil {
		return nil, err
	}
	pin := &Pin{}
	if err := json.Unmarshal(data, pin); err != nil {
		return nil, err
	}
	// the icons are where the pin's folder is now
	pin.Icons = iconsIn(dir)
	return pin, nil
}

func iconsIn(dir string) Icons {
	icons := Icons{
		Png:      map[int]string{},
		Adaptive: filepath.Join(dir, "adaptive.png"),
		Ico:      filepath.Join(dir, "icon.ico"),
		Icns:     filepath.Join(dir, "icon.icns"),
	}
	for _, size := range PngSizes {
		icons.Png[size] = filepath.Join(dir, "icon-"+strconv.Itoa(size)+".png")
	}
	return icons
}

// AddPin pins link for caller, replacing the pin of the same link if there
// is one. Another query is another pin of the same project
func AddPin(caller *types.Context, link string, name string, icon []byte) (*Pin, error) {
	parsed, err := ParseOpenLink(link)
	if err != nil {
		return nil, err
	}
	directory, ok := directoryFor(caller, parsed.Project)
	if !ok {
		return nil, errors.New(parsed.Project + " is outside the context's root")
	}
	abs := filepath.Join(store.HostRoot, filepath.FromSlash(parsed.Project))
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return nil, errors.New("no project at " + parsed.Project)
	}

	name = strings.TrimSpace(name)
	if name == "" {
		name = path.Base(parsed.Project)
	}
	if len([]rune(name)) > MaxNameLength {
		return nil, errors.New("the name is longer than 100 characters")
	}
	if strings.ContainsAny(name, "\r\n\x00") {
		return nil, errors.New("the name must be one line")
	}

	img, err := DecodeIcon(icon)
	if err != nil {
		return nil, err
	}

	root, err := pinsDir()
	if err != nil {
		return nil, err
	}

	mutex.Lock()
	defer mutex.Unlock()

	if err := os.MkdirAll(root, 0755); err != nil {
		return nil, err
	}
	key := keyFor(parsed.Project, parsed.Query)
	tmp, err := os.MkdirTemp(root, "."+key+"-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	if _, err := WriteIcons(img, tmp); err != nil {
		return nil, err
	}
	pin := &Pin{
		Key:     key,
		Project: parsed.Project,
		Link:    LinkFor(parsed.Action, parsed.Project, parsed.Query),
		Name:    name,
		Updated: time.Now().UnixMilli(),
	}
	data, err := json.MarshalIndent(pin, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "pin.json"), data, 0644); err != nil {
		return nil, err
	}

	dir := filepath.Join(root, key)
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return nil, err
	}

	pin.Directory = directory
	pin.Icons = iconsIn(dir)
	return pin, nil
}

// RemovePin unpins a link for caller, returning the pin it removed. A link
// that isn't pinned, or a project path, unpins the project's pin when it has
// only one
func RemovePin(caller *types.Context, linkOrProject string) (*Pin, error) {
	project := ""
	key := ""
	if parsed, err := ParseOpenLink(linkOrProject); err == nil {
		project = parsed.Project
		key = keyFor(parsed.Project, parsed.Query)
	} else if strings.HasPrefix(linkOrProject, "fullstacked:") {
		return nil, err
	} else if project, err = CleanProject(strings.TrimPrefix(linkOrProject, "./")); err != nil {
		return nil, err
	}

	directory, ok := directoryFor(caller, project)
	if !ok {
		return nil, errors.New(project + " is outside the context's root")
	}
	root, err := pinsDir()
	if err != nil {
		return nil, err
	}

	mutex.Lock()
	defer mutex.Unlock()

	pin, err := readPin(filepath.Join(root, key))
	if key == "" || err != nil || pin.Project != project {
		pins := projectPins(project)
		switch len(pins) {
		case 0:
			return nil, errors.New(project + " is not pinned")
		case 1:
			pin = pins[0]
		default:
			links := []string{}
			for _, p := range pins {
				links = append(links, p.Link)
			}
			return nil, errors.New(project + " has " + strconv.Itoa(len(pins)) + " pins, unpin one by its link: " + strings.Join(links, ", "))
		}
	}
	if err := os.RemoveAll(filepath.Join(root, pin.Key)); err != nil {
		return nil, err
	}
	pin.Directory = directory
	return pin, nil
}

// ListPins lists the pins of the projects in caller's root, by name
func ListPins(caller *types.Context) ([]*Pin, error) {
	root, err := pinsDir()
	if err != nil {
		return nil, err
	}

	mutex.Lock()
	entries, err := os.ReadDir(root)
	mutex.Unlock()
	if err != nil {
		if os.IsNotExist(err) {
			return []*Pin{}, nil
		}
		return nil, err
	}

	pins := []*Pin{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		pin, err := readPin(filepath.Join(root, entry.Name()))
		if err != nil {
			continue
		}
		directory, ok := directoryFor(caller, pin.Project)
		if !ok {
			continue
		}
		pin.Directory = directory
		pins = append(pins, pin)
	}
	sort.Slice(pins, func(i, j int) bool {
		if pins[i].Name == pins[j].Name {
			return pins[i].Project < pins[j].Project
		}
		return strings.ToLower(pins[i].Name) < strings.ToLower(pins[j].Name)
	})
	return pins, nil
}

// ResolveLink reads an open link for caller: its project, where that is for
// the caller, and its pin: the link's own, else one of its project's, so
// params edited in an OS shortcut still run.
func ResolveLink(caller *types.Context, link string) (*Resolved, error) {
	parsed, err := ParseOpenLink(link)
	if err != nil {
		return nil, err
	}
	resolved := &Resolved{Action: parsed.Action, Project: parsed.Project, Query: parsed.Query}
	directory, ok := directoryFor(caller, parsed.Project)
	if !ok {
		return resolved, nil
	}
	resolved.Directory = directory
	abs := filepath.Join(store.HostRoot, filepath.FromSlash(parsed.Project))
	if info, err := os.Stat(abs); err == nil && info.IsDir() {
		resolved.Exists = true
	}
	if root, err := pinsDir(); err == nil {
		mutex.Lock()
		pin, err := readPin(filepath.Join(root, keyFor(parsed.Project, parsed.Query)))
		if err != nil || pin.Project != parsed.Project {
			pin, err = nil, errors.New("no pin")
			if pins := projectPins(parsed.Project); len(pins) > 0 {
				pin, err = pins[0], nil
			}
		}
		mutex.Unlock()
		if err == nil {
			pin.Directory = directory
			resolved.Pin = pin
		}
	}
	return resolved, nil
}

func stringArg(data []types.DeserializedData, i int) string {
	if len(data) > i && data[i].Type == types.STRING {
		return data[i].Data.(string)
	}
	return ""
}

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	response.Type = types.CoreResponseData
	switch header.Fn {
	case Add:
		var icon []byte
		if len(data) > 2 && data[2].Type == types.BUFFER {
			icon = data[2].Data.([]byte)
		}
		pin, err := AddPin(ctx, stringArg(data, 0), stringArg(data, 1), icon)
		if err != nil {
			return err
		}
		response.Data = pin
		return nil
	case Remove:
		pin, err := RemovePin(ctx, stringArg(data, 0))
		if err != nil {
			return err
		}
		response.Data = pin
		return nil
	case List:
		pins, err := ListPins(ctx)
		if err != nil {
			return err
		}
		response.Data = pins
		return nil
	case Resolve:
		resolved, err := ResolveLink(ctx, stringArg(data, 0))
		if err != nil {
			return err
		}
		response.Data = resolved
		return nil
	}
	return errors.New("unknown pins function")
}
