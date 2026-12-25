package agents

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/coder/acp-go-sdk"
)

// The files a client attaches to a prompt. They are sent in parts over its
// connection (attach, then write), and kept on the agent's computer next to
// the threads: outside of the project, where git would pick them up.
//
//	<config>/files/<thread>/<file id>/<name>
//
// The harness is told where they are and opens them with its own tools. They
// aren't sent to it as ACP images or resources: harnesses don't take the same
// kinds, and one image too large for the model fails every turn after it.

const (
	// MaxFile is the largest file, in bytes
	MaxFile = 200 << 20
	// files of one prompt
	maxFiles = 20
	// files attached to a thread and not sent yet
	maxUnsent = 50
	// in bytes, below what every file system takes
	maxName = 120
)

// next to a file until it is sent with a prompt: a server that starts
// removes those that never were
const unsentMark = ".unsent"

// Attached is a file attached to a thread
type Attached struct {
	Id   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	// how much of it was received: what a client sends next starts there
	Written int64 `json:"written"`

	path string
}

func filesDir(thread string) (string, error) {
	dir, err := ConfigDir()
	return filepath.Join(dir, "files", thread), err
}

// attach makes room for a file, received by write
func (t *threads) attach(th *thread, name string, size int64) (Attached, error) {
	if size < 0 || size > MaxFile {
		return Attached{}, fmt.Errorf("%s is too large: %d MB at most", name, MaxFile>>20)
	}
	th.filesMutex.Lock()
	defer th.filesMutex.Unlock()
	if len(th.unsent) >= maxUnsent {
		return Attached{}, errors.New("too many files are attached already")
	}
	dir, err := filesDir(th.info.Id)
	if err != nil {
		return Attached{}, err
	}
	file := &Attached{Id: newId(), Name: cleanName(name), Size: size}
	dir = filepath.Join(dir, file.Id)
	file.path = filepath.Join(dir, file.Name)
	err = os.MkdirAll(dir, 0o700)
	for _, path := range []string{filepath.Join(dir, unsentMark), file.path} {
		if err == nil {
			err = os.WriteFile(path, nil, 0o600)
		}
	}
	if err != nil {
		os.RemoveAll(dir)
		return Attached{}, err
	}
	if th.unsent == nil {
		th.unsent = map[string]*Attached{}
	}
	th.unsent[file.Id] = file
	return *file, nil
}

// write adds the part of a file that starts at offset. A part received
// already changes nothing: a client that lost its connection before the answer
// sends it again, and reads in Written where to go on from.
func (t *threads) write(th *thread, id string, offset int64, data []byte) (Attached, error) {
	th.filesMutex.Lock()
	defer th.filesMutex.Unlock()
	file, err := th.attached(id)
	if err != nil {
		return Attached{}, err
	}
	if offset != file.Written {
		return *file, nil
	}
	if offset+int64(len(data)) > file.Size {
		return Attached{}, fmt.Errorf("%s is larger than announced", file.Name)
	}
	f, err := os.OpenFile(file.path, os.O_WRONLY, 0)
	if err != nil {
		return Attached{}, err
	}
	_, err = f.WriteAt(data, offset)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return Attached{}, err
	}
	file.Written += int64(len(data))
	return *file, nil
}

// detach removes a file that wasn't sent
func (t *threads) detach(th *thread, id string) error {
	th.filesMutex.Lock()
	defer th.filesMutex.Unlock()
	file, err := th.attached(id)
	if err != nil {
		return err
	}
	delete(th.unsent, id)
	return os.RemoveAll(filepath.Dir(file.path))
}

// attached is under filesMutex, as the two below
func (th *thread) attached(id string) (*Attached, error) {
	file, ok := th.unsent[id]
	if !ok {
		return nil, errors.New("a file is no longer there: attach it again")
	}
	return file, nil
}

// toSend are the files of a prompt, received whole
func (th *thread) toSend(ids []string) ([]Attached, error) {
	if len(ids) > maxFiles {
		return nil, fmt.Errorf("%d files at most with a prompt", maxFiles)
	}
	files := []Attached{}
	for _, id := range ids {
		file, err := th.attached(id)
		if err != nil {
			return nil, err
		}
		if file.Written < file.Size {
			return nil, fmt.Errorf("%s isn't received whole yet", file.Name)
		}
		files = append(files, *file)
	}
	return files, nil
}

// sent keeps the files for as long as the thread
func (th *thread) sent(files []Attached) {
	for _, file := range files {
		delete(th.unsent, file.Id)
		os.Remove(filepath.Join(filepath.Dir(file.path), unsentMark))
	}
}

// removeUnsent forgets what was attached and never sent, before a restart
func (t *threads) removeUnsent() {
	for id := range t.list {
		dir, err := filesDir(id)
		if err != nil {
			return
		}
		marks, _ := filepath.Glob(filepath.Join(dir, "*", unsentMark))
		for _, mark := range marks {
			os.RemoveAll(filepath.Dir(mark))
		}
	}
}

// names Windows keeps for its devices, whatever their extension
var reservedName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com\d|lpt\d)(\.|$)`)

// cleanName is a file's name without its folders or what a file system (or
// the line that names it to the harness) can't take
func cleanName(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || !unicode.IsPrint(r) && !unicode.IsSpace(r) || strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(name, "_"))
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if name == "" || name == unsentMark || reservedName.MatchString(name) {
		name = "file_" + strings.TrimLeft(name, ".")
	}
	if len(name) > maxName {
		extension := filepath.Ext(name)
		if len(extension) > 20 {
			extension = ""
		}
		name = strings.ToValidUTF8(name[:maxName-len(extension)], "") + extension
	}
	return name
}

const (
	filesStart = "[Files from the user, given by FullStacked]"
	filesEnd   = "[End of files]"
)

// filesText tells the harness where the files are
func filesText(files []Attached) string {
	lines := []string{
		filesStart,
		"The user attached these files to this message. Open them with your own tools. They are kept outside of the project: copy one into it if the project needs it.",
	}
	for _, file := range files {
		lines = append(lines, fmt.Sprintf("- %s (%d bytes)", file.path, file.Size))
	}
	return strings.Join(append(lines, filesEnd), "\n")
}

var fileLine = regexp.MustCompile(`^- (.+) \((\d+) bytes\)$`)

// filesIn takes the files out of a text that has filesText in it
func filesIn(text string) (string, []Attached) {
	before, rest, found := strings.Cut(text, filesStart)
	if !found {
		return text, nil
	}
	told, after, _ := strings.Cut(rest, "\n"+filesEnd)
	files := []Attached{}
	for _, line := range strings.Split(told, "\n") {
		if m := fileLine.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			size, _ := strconv.ParseInt(m[2], 10, 64)
			files = append(files, Attached{Name: filepath.Base(m[1]), Size: size, path: m[1]})
		}
	}
	return before + after, files
}

// link is the file as readers of the thread see it: ACP's resource_link
func (a Attached) link() acp.ContentBlock {
	path := filepath.ToSlash(a.path)
	if !strings.HasPrefix(path, "/") {
		// C:/...
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path}
	block := acp.ResourceLinkBlock(a.Name, uri.String())
	block.ResourceLink.Size = &a.Size
	return block
}

// setFiles lets the session's harness read the files attached to thread
func (s *Session) setFiles(thread string) {
	dir, err := filesDir(thread)
	if err != nil {
		return
	}
	s.mutex.Lock()
	s.files = dir
	s.mutex.Unlock()
}

// readable is path if the harness may read it through the client: in its
// project, or a file attached to its thread
func (s *Session) readable(path string) (string, error) {
	inside, err := s.inside(path)
	if err == nil {
		return inside, nil
	}
	s.mutex.Lock()
	files := s.files
	s.mutex.Unlock()
	if rel, e := filepath.Rel(files, filepath.Clean(path)); files != "" && e == nil && fs.ValidPath(filepath.ToSlash(rel)) {
		return filepath.Clean(path), nil
	}
	return "", err
}
