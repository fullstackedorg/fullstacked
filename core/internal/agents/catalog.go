package agents

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// The harnesses this release runs, pinned and tested, in the ACP Registry's
// format (github.com/agentclientprotocol/registry): a custom ACP agent later
// is one more entry. Our additions to the format: subscription, mode, env,
// detect, command, install, and per binary sha512 (instead of sha256) and brotli (a file to
// decompress after extraction).
//
//go:embed catalog.json
var catalogJSON []byte

type Catalog struct {
	Harnesses []Entry `json:"harnesses"`
	// what harnesses need to run (Node for npm harnesses)
	Tools []Entry `json:"tools"`
}

type Entry struct {
	Id      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	// the subscription that signs it in, in the user's terms
	Subscription string `json:"subscription,omitempty"`
	// its id in the ACP Registry
	Registry string `json:"registry,omitempty"`
	// its mode that asks before editing; none when its default does
	Mode string `json:"mode,omitempty"`
	// for every platform (self-updates off)
	Env map[string]string `json:"env,omitempty"`
	// its own CLI's commands, to find it already on the computer
	Detect []string `json:"detect,omitempty"`
	// the programs that speak ACP for it, looked for on PATH
	Command []string `json:"command"`
	// how the user installs it: its provider's command or page
	Install      string       `json:"install"`
	Distribution Distribution `json:"distribution"`
}

type Distribution struct {
	Binary map[string]Binary `json:"binary,omitempty"`
	Npx    *Npx              `json:"npx,omitempty"`
}

type Binary struct {
	// an archive (.zip, .tar.gz, .tgz) or the executable itself
	Archive string `json:"archive"`
	Sha256  string `json:"sha256,omitempty"`
	Sha512  string `json:"sha512,omitempty"`
	// relative to the extracted archive
	Cmd  string            `json:"cmd"`
	Args []string          `json:"args,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
	// a brotli file to decompress next to it, without its .br
	Brotli string `json:"brotli,omitempty"`
}

type Npx struct {
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

var catalog = func() Catalog {
	var c Catalog
	if err := json.Unmarshal(catalogJSON, &c); err != nil {
		panic("agents: catalog.json: " + err.Error())
	}
	return c
}()

func Harnesses() []Entry {
	return append([]Entry(nil), catalog.Harnesses...)
}

func Harness(id string) (Entry, bool) {
	return find(catalog.Harnesses, id)
}

func tool(id string) (Entry, bool) {
	return find(catalog.Tools, id)
}

func find(entries []Entry, id string) (Entry, bool) {
	for _, e := range entries {
		if e.Id == id {
			return e, true
		}
	}
	return Entry{}, false
}

// Platform is this computer's key in the registry's format
// (darwin-aarch64, linux-x86_64-musl, windows-x86_64)
func Platform() string {
	osName := runtime.GOOS
	arch := map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[runtime.GOARCH]
	if arch == "" {
		arch = runtime.GOARCH
	}
	key := osName + "-" + arch
	if osName == "linux" && musl() {
		key += "-musl"
	}
	return key
}

func musl() bool {
	matches, _ := filepath.Glob("/lib/ld-musl-*")
	return len(matches) > 0
}

// binaryFor picks the entry's build for this platform: a musl Linux takes
// the glibc build when there is no musl one (it may still run)
func (e Entry) binaryFor(platform string) (Binary, bool) {
	if b, ok := e.Distribution.Binary[platform]; ok {
		return b, true
	}
	b, ok := e.Distribution.Binary[strings.TrimSuffix(platform, "-musl")]
	return b, ok
}

// Available tells if the entry runs on this platform
func (e Entry) Available() bool {
	if e.Distribution.Npx != nil {
		_, ok := tool("node")
		return ok && toolAvailable("node")
	}
	_, ok := e.binaryFor(Platform())
	return ok
}

func toolAvailable(id string) bool {
	t, ok := tool(id)
	if !ok {
		return false
	}
	_, ok = t.binaryFor(Platform())
	return ok
}

// Platforms lists where the entry runs, for messages
func (e Entry) Platforms() []string {
	if e.Distribution.Npx != nil {
		t, _ := tool("node")
		e = t
	}
	list := []string{}
	for p := range e.Distribution.Binary {
		list = append(list, p)
	}
	sort.Strings(list)
	return list
}

// ToolsDir is where harnesses and their tools are installed: one folder per
// id and version, so an update never touches a running harness's files
var ToolsDir = func() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "fullstacked", "tools"), nil
}

func (e Entry) folder() (string, error) {
	tools, err := ToolsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(tools, e.Id, e.Version), nil
}

func (e Entry) String() string {
	return fmt.Sprintf("%s %s", e.Name, e.Version)
}
