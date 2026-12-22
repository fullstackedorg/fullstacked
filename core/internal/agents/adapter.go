package agents

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"fullstackedorg/fullstacked/internal/packages"
)

// An Adapter speaks ACP for a harness whose own program doesn't (Claude Code,
// Codex). It is a script from npm that starts the user's program: it holds no
// harness, which its package only has as an optional dependency.
type Adapter struct {
	// its npm package, at the version tested: <name>@<version>
	Package string `json:"package"`
	// the environment variable that gives it the harness's program
	Program string `json:"program"`
	// the oldest harness it works with
	Minimum string `json:"minimum,omitempty"`
}

// AdaptersDir is where adapters are kept, in a folder per package and version
var AdaptersDir = func() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "fullstacked", "adapters"), nil
}

// adapters run on the Node that runs the CLI
var nodePath = os.Executable

var fetchPackage = func(dir, spec string) error {
	return packages.InstallInto(dir, []string{spec})
}

var preparing sync.Mutex

func (a *Adapter) name() string {
	return a.Package[:strings.LastIndex(a.Package, "@")]
}

func (a *Adapter) version() string {
	return a.Package[strings.LastIndex(a.Package, "@")+1:]
}

// folder of every version of the adapter
func (a *Adapter) folder() (string, error) {
	dir, err := AdaptersDir()
	return filepath.Join(dir, path.Base(a.name())), err
}

// Script is the adapter's script, once fetched
func (a *Adapter) Script() (string, bool) {
	folder, err := a.folder()
	if err != nil {
		return "", false
	}
	script, err := a.scriptIn(filepath.Join(folder, a.version()))
	return script, err == nil
}

func (a *Adapter) scriptIn(dir string) (string, error) {
	folder := filepath.Join(dir, "node_modules", filepath.FromSlash(a.name()))
	data, err := os.ReadFile(filepath.Join(folder, "package.json"))
	if err != nil {
		return "", err
	}
	var pkg struct {
		Bin map[string]string `json:"bin"`
	}
	json.Unmarshal(data, &pkg)
	bin := pkg.Bin[path.Base(a.name())]
	if bin == "" || !filepath.IsLocal(filepath.FromSlash(bin)) {
		return "", fmt.Errorf("%s has no script to run", a.Package)
	}
	script := filepath.Join(folder, filepath.FromSlash(bin))
	_, err = os.Stat(script)
	return script, err
}

// Prepare fetches the adapter unless it is there, and returns its script. A
// new version replaces the earlier ones.
func (a *Adapter) Prepare() (string, error) {
	preparing.Lock()
	defer preparing.Unlock()
	if script, ok := a.Script(); ok {
		return script, nil
	}
	folder, err := a.folder()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}

	// fetched aside, then moved in place whole
	tmp, err := os.MkdirTemp(folder, ".")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	manifest := []byte(`{"name":"fullstacked-adapter","private":true}`)
	if err := os.WriteFile(filepath.Join(tmp, "package.json"), manifest, 0o644); err != nil {
		return "", err
	}
	if err := fetchPackage(tmp, a.Package); err != nil {
		return "", err
	}
	if _, err := a.scriptIn(tmp); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, filepath.Join(folder, a.version())); err != nil {
		// another CLI fetched it meanwhile
		if script, ok := a.Script(); ok {
			return script, nil
		}
		return "", err
	}

	entries, _ := os.ReadDir(folder)
	for _, entry := range entries {
		if entry.Name() != a.version() && !strings.HasPrefix(entry.Name(), ".") {
			os.RemoveAll(filepath.Join(folder, entry.Name()))
		}
	}
	script, _ := a.Script()
	return script, nil
}
