package agents

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// adapters run on the Node of this computer: the CLI isn't what runs the tests
func useNodeOnPath(t *testing.T) {
	t.Helper()
	previous := nodePath
	nodePath = func() (string, error) { return exec.LookPath("node") }
	t.Cleanup(func() { nodePath = previous })
}

// adaptersIn keeps adapters in a folder of the test, and counts the fetches
func adaptersIn(t *testing.T, fetch func(dir, spec string) error) (folder string, fetches *int) {
	t.Helper()
	folder = t.TempDir()
	fetches = new(int)
	previousDir, previousFetch := AdaptersDir, fetchPackage
	AdaptersDir = func() (string, error) { return folder, nil }
	fetchPackage = func(dir, spec string) error {
		*fetches++
		return fetch(dir, spec)
	}
	t.Cleanup(func() { AdaptersDir, fetchPackage = previousDir, previousFetch })
	return folder, fetches
}

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func packageWith(t *testing.T, manifest string) func(dir, spec string) error {
	return func(dir, spec string) error {
		folder := filepath.Join(dir, "node_modules", "@acp", "some-acp")
		write(t, filepath.Join(folder, "package.json"), manifest)
		write(t, filepath.Join(folder, "dist", "index.js"), "")
		return nil
	}
}

const goodManifest = `{"bin":{"some-acp":"dist/index.js"}}`

// a computer with nothing on it but the program, where folder says
func installed(t *testing.T, name string, folder ...string) (home, program string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "local"))
	t.Setenv("PATH", filepath.Join(home, "bin"))
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	program = filepath.Join(append(append([]string{home}, folder...), name)...)
	write(t, program, "")
	return home, program
}

func TestFindOnPathThenWhereInstallersPutIt(t *testing.T) {
	e := Entry{Command: "some-harness"}
	home, late := installed(t, "some-harness", ".local", "bin")
	if path, ok := Find(e); !ok || path != late {
		t.Errorf("found %q %v, not %s", path, ok, late)
	}
	onPath := filepath.Join(home, "bin", filepath.Base(late))
	write(t, onPath, "")
	if path, _ := Find(e); path != onPath {
		t.Errorf("found %q, not %s", path, onPath)
	}
	if _, ok := Find(Entry{Command: "another"}); ok {
		t.Error("found a program that isn't there")
	}
}

func TestCommandOfAHarnessThatSpeaksACP(t *testing.T) {
	_, program := installed(t, "some-harness", "bin")
	spec, err := Command(Entry{Command: "some-harness", Args: []string{"acp"}, Env: map[string]string{"A": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Path != program || !slices.Equal(spec.Args, []string{"acp"}) || !slices.Equal(spec.Env, []string{"A=1"}) {
		t.Errorf("%+v", spec)
	}
}

func TestCommandThroughAnAdapter(t *testing.T) {
	_, program := installed(t, "some-harness", "bin")
	folder, fetches := adaptersIn(t, packageWith(t, goodManifest))
	e := Entry{Name: "Some", Command: "some-harness", Adapter: &Adapter{Package: "@acp/some-acp@1.0.0", Program: "SOME_PROGRAM"}}

	script := filepath.Join(folder, "some-acp", "1.0.0", "node_modules", "@acp", "some-acp", "dist", "index.js")
	for range 2 {
		spec, err := Command(e)
		if err != nil {
			t.Fatal(err)
		}
		node, _ := os.Executable()
		if spec.Path != node || !slices.Equal(spec.Args, []string{script}) || !slices.Equal(spec.Env, []string{"SOME_PROGRAM=" + program}) {
			t.Errorf("%+v", spec)
		}
	}
	if *fetches != 1 {
		t.Errorf("fetched %d times", *fetches)
	}

	// the next release's version replaces it
	e.Adapter = &Adapter{Package: "@acp/some-acp@1.1.0", Program: "SOME_PROGRAM"}
	if _, err := Command(e); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(filepath.Join(folder, "some-acp"))
	if len(left) != 1 || left[0].Name() != "1.1.0" {
		t.Errorf("left %v", left)
	}
}

func TestNoAdapterFetchedForAMissingHarness(t *testing.T) {
	installed(t, "another", "bin")
	_, fetches := adaptersIn(t, packageWith(t, goodManifest))
	_, err := Command(Entry{Name: "Some", Install: "https://some", Command: "some-harness", Adapter: &Adapter{Package: "@acp/some-acp@1.0.0"}})
	if err == nil || !strings.Contains(err.Error(), "not installed (https://some)") || *fetches != 0 {
		t.Errorf("%v, %d fetches", err, *fetches)
	}
}

func TestPrepareKeepsNothingOfAFailedFetch(t *testing.T) {
	a := &Adapter{Package: "@acp/some-acp@1.0.0"}
	for name, fetch := range map[string]func(dir, spec string) error{
		"offline":        func(dir, spec string) error { return errors.New("offline") },
		"no script":      packageWith(t, `{}`),
		"script outside": packageWith(t, `{"bin":{"some-acp":"../../../../x.js"}}`),
	} {
		folder, _ := adaptersIn(t, fetch)
		if _, err := a.Prepare(); err == nil {
			t.Errorf("%s: no error", name)
		}
		if left, _ := os.ReadDir(filepath.Join(folder, "some-acp")); len(left) != 0 {
			t.Errorf("%s: left %v", name, left)
		}
	}
}

func TestTooOld(t *testing.T) {
	e := Entry{Adapter: &Adapter{Minimum: "2.1.327"}}
	for version, want := range map[string]bool{"2.1.326": true, "2.1.327": false, "2.10.0": false, "": false} {
		if e.tooOld(version) != want {
			t.Errorf("%q: %v", version, !want)
		}
	}
	if (Entry{}).tooOld("0.1.0") {
		t.Error("too old for no adapter")
	}
}

func TestCatalog(t *testing.T) {
	ids := map[string]bool{}
	for _, e := range Harnesses() {
		if e.Id == "" || e.Name == "" || e.Subscription == "" || e.Command == "" || !strings.HasPrefix(e.Install, "https://") || ids[e.Id] {
			t.Errorf("%+v", e)
		}
		ids[e.Id] = true
		if a := e.Adapter; a != nil && (a.Program == "" || !versionPattern.MatchString(a.version())) {
			t.Errorf("%s: %+v", e.Id, a)
		}
	}
}
