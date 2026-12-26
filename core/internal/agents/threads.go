package agents

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/acp-go-sdk"
)

// The state of a thread
type ThreadState = string

const (
	// no harness runs it: the next prompt (or reader) resumes it
	ThreadIdle ThreadState = "idle"
	// its harness waits for a prompt
	ThreadReady ThreadState = "ready"
	// a turn is running
	ThreadWorking ThreadState = "working"
	// a turn waits for the user: a permission or a question
	ThreadWaiting ThreadState = "waiting"
)

// ThreadInfo is a thread as clients see it: a conversation with a harness in
// a project of the agent's folder.
type ThreadInfo struct {
	Id      string `json:"id"`
	Harness string `json:"harness"`
	// the project's folder in the agent's, "" for the agent's folder itself
	Project string `json:"project"`
	// the start of its first prompt
	Title string `json:"title"`
	// milliseconds since 1970
	CreatedAt int64       `json:"createdAt"`
	UpdatedAt int64       `json:"updatedAt"`
	State     ThreadState `json:"state"`
	// the program that started it (Scope.Source), absent for the user
	Source string `json:"source,omitempty"`
}

// thread outlives its harness: what is saved is enough to resume it
// (session/load) after the server restarted
type thread struct {
	// saved, under the threads' mutex
	info  ThreadInfo
	acpId string
	// the mode a client set, "" for the catalog's: a thread made safer must
	// not come back with full permission
	mode string

	// one start of its harness at a time
	starting sync.Mutex
	// its harness's session, the last one; under the threads' mutex
	session *Session

	filesMutex sync.Mutex
	// the files attached and not sent yet, by id
	unsent map[string]*Attached
}

type savedThread struct {
	ThreadInfo
	AcpId string `json:"acpId"`
	Mode  string `json:"mode,omitempty"`
}

// threads are the conversations of one agent folder, saved in the config
// folder under the folder's id
type threads struct {
	folder string
	// starts a harness's session in a thread's folder
	start func(harness, root, load, mode, source string) (*Session, error)

	mutex  sync.Mutex
	list   map[string]*thread
	closed bool
}

// folderId names an agent folder without telling its path
func folderId(folder string) string {
	sum := sha256.Sum256([]byte(folder))
	return hex.EncodeToString(sum[:6])
}

func openThreads(folder string, serve ServeOptions) (*threads, error) {
	start := func(harness, root, load, mode, source string) (*Session, error) {
		lines := serve.Briefing
		if source != "" {
			lines += "\n" + SourceBriefing
		}
		return startHarness(harness, serve.Path, Options{
			Root:       root,
			Load:       load,
			Mode:       mode,
			Briefing:   briefingWith(lines),
			McpServers: serve.McpServers,
		})
	}
	t := &threads{folder: folder, start: start, list: map[string]*thread{}}
	saved := []savedThread{}
	if err := readConfig(t.file(), &saved); err != nil {
		return nil, fmt.Errorf("the saved threads can't be read: %w", err)
	}
	for _, s := range saved {
		t.list[s.Id] = &thread{info: s.ThreadInfo, acpId: s.AcpId, mode: s.Mode}
	}
	t.removeUnsent()
	return t, nil
}

func (t *threads) file() string {
	return "threads-" + folderId(t.folder) + ".json"
}

// save is called under the mutex
func (t *threads) save() error {
	saved := []savedThread{}
	for _, thread := range t.list {
		info := thread.info
		info.State = ThreadIdle
		saved = append(saved, savedThread{ThreadInfo: info, AcpId: thread.acpId, Mode: thread.mode})
	}
	sort.Slice(saved, func(i, j int) bool { return saved[i].CreatedAt < saved[j].CreatedAt })
	return writeConfig(t.file(), saved)
}

// startHarness gives the harness, and what it runs, the programs of path first
func startHarness(harness, path string, options Options) (*Session, error) {
	e, ok := Harness(harness)
	if !ok {
		return nil, fmt.Errorf("no harness %s", harness)
	}
	spec, err := Command(e)
	if err != nil {
		return nil, err
	}
	if path != "" {
		spec.Env = append(spec.Env, "PATH="+path+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	options.Harness = e.Id
	options.Spec = spec
	if options.Mode == "" {
		options.Mode = e.Mode
	}
	s, err := StartSession(options)
	if err != nil && isAuthRequired(err) {
		return nil, fmt.Errorf("%s isn't signed in: run `fullstacked agent login %s` on the agent's computer", e.Name, e.Id)
	}
	return s, err
}

// projects are the folders of the agent's folder
func (t *threads) projects() ([]string, error) {
	entries, err := os.ReadDir(t.folder)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && entry.Name() != "node_modules" {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// cleanProject is project as threads name it: relative to the agent's
// folder, with slashes, "" for the folder itself
func cleanProject(project string) (string, error) {
	if project == "" {
		return "", nil
	}
	local := filepath.FromSlash(project)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("%s is not a project of this agent", project)
	}
	clean := filepath.ToSlash(filepath.Clean(local))
	if clean == "." {
		return "", nil
	}
	return clean, nil
}

func (t *threads) root(project string) string {
	return filepath.Join(t.folder, filepath.FromSlash(project))
}

// create starts a thread in project (cleaned), for a program when it has a
// source
func (t *threads) create(harness, project, source string) (*thread, error) {
	s, err := t.start(harness, t.root(project), "", "", source)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	created := &thread{
		info:    ThreadInfo{Id: newId(), Harness: harness, Project: project, CreatedAt: now, UpdatedAt: now, Source: source},
		acpId:   s.AcpId(),
		session: s,
	}
	s.setFiles(created.info.Id)
	t.mutex.Lock()
	closed := t.closed
	if !closed {
		t.list[created.info.Id] = created
		err = t.save()
	}
	t.mutex.Unlock()
	if closed {
		s.Close()
		return nil, errServerClosed
	}
	return created, err
}

var errServerClosed = errors.New("the agent server is closing")

func (t *threads) get(id string) (*thread, bool) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	found, ok := t.list[id]
	return found, ok
}

// info is what clients see of th now
func (t *threads) info(th *thread) ThreadInfo {
	t.mutex.Lock()
	info, s := th.info, th.session
	t.mutex.Unlock()
	info.State = ThreadIdle
	if s != nil {
		info.State = s.State()
	}
	return info
}

// all lists the threads, the last used first
func (t *threads) all() []*thread {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	list := make([]*thread, 0, len(t.list))
	for _, th := range t.list {
		list = append(list, th)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].info.UpdatedAt > list[j].info.UpdatedAt })
	return list
}

// running is the thread's session if its harness runs
func (t *threads) running(th *thread) (*Session, bool) {
	t.mutex.Lock()
	s := th.session
	t.mutex.Unlock()
	return s, s != nil && s.State() != ThreadIdle
}

// resume gives the thread's session, its harness started again and the
// conversation loaded if none runs
func (t *threads) resume(th *thread) (*Session, error) {
	th.starting.Lock()
	defer th.starting.Unlock()
	if s, ok := t.running(th); ok {
		return s, nil
	}
	s, err := t.start(th.info.Harness, t.root(th.info.Project), th.acpId, th.mode, th.info.Source)
	if err != nil {
		return nil, fmt.Errorf("the thread can't be resumed: %w", err)
	}
	s.setFiles(th.info.Id)
	t.mutex.Lock()
	defer t.mutex.Unlock()
	if t.closed {
		go s.Close()
		return nil, errServerClosed
	}
	th.session = s
	return s, nil
}

// prompt sends text with the files attached under these ids; either can be
// left out. noteFor tells what goes ahead of it.
func (t *threads) prompt(th *thread, text string, ids []string, noteFor func(ThreadInfo) string) error {
	s, err := t.resume(th)
	if err != nil {
		return err
	}
	if s.State() == ThreadWorking || s.State() == ThreadWaiting {
		return ErrBusy
	}
	note := noteFor(t.info(th))
	th.filesMutex.Lock()
	files, err := th.toSend(ids)
	if err == nil {
		blocks := []acp.ContentBlock{}
		if text != "" {
			blocks = append(blocks, acp.TextBlock(text))
		}
		if err = s.PromptWith(note, blocks, files...); err == nil {
			th.sent(files)
		}
	}
	th.filesMutex.Unlock()
	if err != nil {
		return err
	}
	if text == "" {
		text = files[0].Name
	}
	t.mutex.Lock()
	defer t.mutex.Unlock()
	if th.info.Title == "" {
		th.info.Title = title(text)
	}
	th.info.UpdatedAt = time.Now().UnixMilli()
	return t.save()
}

func (t *threads) setMode(th *thread, s *Session, mode string) error {
	if err := s.SetMode(mode); err != nil {
		return err
	}
	t.mutex.Lock()
	defer t.mutex.Unlock()
	th.mode = mode
	return t.save()
}

const titleLength = 80

func title(prompt string) string {
	line := strings.Join(strings.Fields(prompt), " ")
	if runes := []rune(line); len(runes) > titleLength {
		return string(runes[:titleLength-1]) + "…"
	}
	return line
}

// close ends every harness; the threads stay saved
func (t *threads) close() {
	t.mutex.Lock()
	t.closed = true
	sessions := []*Session{}
	for _, th := range t.list {
		if th.session != nil {
			sessions = append(sessions, th.session)
		}
	}
	t.mutex.Unlock()

	var ended sync.WaitGroup
	for _, s := range sessions {
		ended.Go(s.Close)
	}
	ended.Wait()
}
