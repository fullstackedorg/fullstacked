package agents

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
)

// a program, as far as the installer can tell
var elf = append([]byte{0x7f, 'E', 'L', 'F'}, []byte("program")...)

type served map[string][]byte

func serve(t *testing.T, files served) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if data, ok := files[r.URL.Path]; ok {
			w.Write(data)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ts.Close)
	tools := t.TempDir()
	ToolsDir = func() (string, error) { return tools, nil }
	t.Cleanup(func() { ToolsDir = defaultToolsDir })
	return ts.URL
}

var defaultToolsDir = ToolsDir

func sum256(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func entryWith(id string, b Binary) Entry {
	return Entry{Id: id, Name: id, Version: "1.0.0", Env: map[string]string{"FROM_ENTRY": "1"},
		Distribution: Distribution{Binary: map[string]Binary{Platform(): b}}}
}

func zipOf(t *testing.T, files map[string][]byte) []byte {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, data := range files {
		// no Unix modes, as zips made on Windows
		f, _ := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		f.Write(data)
	}
	w.Close()
	return buf.Bytes()
}

type tarFile struct {
	name string
	mode int64
	data []byte
	link string
}

func tarGzOf(files ...tarFile) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	w := tar.NewWriter(gz)
	for _, f := range files {
		if f.link != "" {
			w.WriteHeader(&tar.Header{Name: f.name, Typeflag: tar.TypeSymlink, Linkname: f.link, Mode: 0o777})
			continue
		}
		w.WriteHeader(&tar.Header{Name: f.name, Typeflag: tar.TypeReg, Mode: f.mode, Size: int64(len(f.data))})
		w.Write(f.data)
	}
	w.Close()
	gz.Close()
	return buf.Bytes()
}

func executable(t *testing.T, path string) bool {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return runtime.GOOS == "windows" || info.Mode()&0o111 != 0
}

func TestInstallZipWithoutModes(t *testing.T) {
	archive := zipOf(t, map[string][]byte{
		"agent":       elf,
		"inner/agent": elf,
		"README.md":   []byte("hello"),
	})
	url := serve(t, served{"/a.zip": archive})
	e := entryWith("zipped", Binary{Archive: url + "/a.zip", Sha256: sum256(archive), Cmd: "./agent", Args: []string{"acp"}, Env: map[string]string{"FROM_BINARY": "1"}})

	var stages []string
	if err := InstallEntry(e, func(p InstallProgress) {
		if len(stages) == 0 || stages[len(stages)-1] != p.Stage {
			stages = append(stages, p.Stage)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(stages, ",") != "download,extract,done" {
		t.Errorf("stages %v", stages)
	}
	if !IsInstalled(e) {
		t.Fatal("not installed")
	}

	spec, err := Command(e)
	if err != nil {
		t.Fatal(err)
	}
	folder, _ := e.folder()
	if spec.Path != filepath.Join(folder, "agent") || strings.Join(spec.Args, " ") != "acp" {
		t.Fatalf("spec %+v", spec)
	}
	env := strings.Join(spec.Env, " ")
	if !strings.Contains(env, "FROM_BINARY=1") || !strings.Contains(env, "FROM_ENTRY=1") {
		t.Fatalf("env %v", spec.Env)
	}
	// programs become executable, other files don't
	if !executable(t, filepath.Join(folder, "agent")) || !executable(t, filepath.Join(folder, "inner", "agent")) {
		t.Error("a program isn't executable")
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(filepath.Join(folder, "README.md")); info.Mode()&0o111 != 0 {
			t.Error("README.md is executable")
		}
	}

	// installed: nothing is downloaded again
	if err := InstallEntry(e, func(p InstallProgress) {
		if p.Stage == "download" {
			t.Error("downloaded again")
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func TestInstallTarGzKeepsModesAndInnerLinks(t *testing.T) {
	archive := tarGzOf(
		tarFile{name: "node-v1/bin/node", mode: 0o755, data: []byte("#!node")},
		tarFile{name: "node-v1/lib/npm-cli.js", mode: 0o644, data: []byte("js")},
		tarFile{name: "node-v1/bin/npm", link: "../lib/npm-cli.js"},
	)
	url := serve(t, served{"/n.tar.gz": archive})
	e := entryWith("tarred", Binary{Archive: url + "/n.tar.gz", Sha256: sum256(archive), Cmd: "./node-v1/bin/node"})
	if err := InstallEntry(e, nil); err != nil {
		t.Fatal(err)
	}
	folder, _ := e.folder()
	if !executable(t, filepath.Join(folder, "node-v1", "bin", "node")) {
		t.Error("bin/node isn't executable")
	}
	if runtime.GOOS != "windows" {
		if data, err := os.ReadFile(filepath.Join(folder, "node-v1", "bin", "npm")); string(data) != "js" {
			t.Errorf("bin/npm: %q %v", data, err)
		}
	}
}

func TestInstallRefusesWhatLeavesTheFolder(t *testing.T) {
	for name, archive := range map[string][]byte{
		"tar path": tarGzOf(tarFile{name: "../escape", mode: 0o644, data: []byte("x")}, tarFile{name: "agent", mode: 0o755, data: elf}),
		"tar link": tarGzOf(tarFile{name: "agent", mode: 0o755, data: elf}, tarFile{name: "out", link: "../../escape"}),
		"zip path": zipOf(t, map[string][]byte{"../escape": []byte("x"), "agent": elf}),
	} {
		t.Run(name, func(t *testing.T) {
			kind := ".tar.gz"
			if strings.HasPrefix(name, "zip") {
				kind = ".zip"
			}
			url := serve(t, served{"/a" + kind: archive})
			e := entryWith("escaping", Binary{Archive: url + "/a" + kind, Sha256: sum256(archive), Cmd: "./agent"})
			if err := InstallEntry(e, nil); err == nil || !strings.Contains(err.Error(), "outside") {
				t.Fatalf("got %v", err)
			}
			tools, _ := ToolsDir()
			if _, err := os.Stat(filepath.Join(tools, "escaping", "escape")); err == nil {
				t.Fatal("a file was written outside of the folder")
			}
			if IsInstalled(e) {
				t.Fatal("installed")
			}
		})
	}
}

func TestInstallChecksums(t *testing.T) {
	archive := zipOf(t, map[string][]byte{"agent": elf})
	url := serve(t, served{"/a.zip": archive})

	wrong := entryWith("wrong", Binary{Archive: url + "/a.zip", Sha256: sum256([]byte("other")), Cmd: "./agent"})
	if err := InstallEntry(wrong, nil); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("got %v", err)
	}
	if IsInstalled(wrong) {
		t.Fatal("installed with a wrong checksum")
	}

	none := entryWith("none", Binary{Archive: url + "/a.zip", Cmd: "./agent"})
	if err := InstallEntry(none, nil); err == nil || !strings.Contains(err.Error(), "no checksum") {
		t.Fatalf("got %v", err)
	}

	sum := sha512.Sum512(archive)
	sha512Entry := entryWith("sha512", Binary{Archive: url + "/a.zip", Sha512: hex.EncodeToString(sum[:]), Cmd: "./agent"})
	if err := InstallEntry(sha512Entry, nil); err != nil {
		t.Fatal(err)
	}
}

func TestInstallABareExecutable(t *testing.T) {
	url := serve(t, served{"/download": elf})
	e := entryWith("bare", Binary{Archive: url + "/download?file=muse-aarch64-macos", Sha256: sum256(elf), Cmd: "./muse"})
	if err := InstallEntry(e, nil); err != nil {
		t.Fatal(err)
	}
	folder, _ := e.folder()
	if data, _ := os.ReadFile(filepath.Join(folder, "muse")); !bytes.Equal(data, elf) || !executable(t, filepath.Join(folder, "muse")) {
		t.Fatal("muse isn't the executable")
	}
}

func TestInstallDecompressesBrotli(t *testing.T) {
	var compressed bytes.Buffer
	w := brotli.NewWriter(&compressed)
	w.Write(elf)
	w.Close()
	archive := tarGzOf(
		tarFile{name: "package/package.json", mode: 0o644, data: []byte("{}")},
		tarFile{name: "package/bin/grok.br", mode: 0o644, data: compressed.Bytes()},
	)
	url := serve(t, served{"/grok.tgz": archive})
	e := entryWith("brotli", Binary{Archive: url + "/grok.tgz", Sha256: sum256(archive), Cmd: "./package/bin/grok", Brotli: "./package/bin/grok.br"})
	if err := InstallEntry(e, nil); err != nil {
		t.Fatal(err)
	}
	folder, _ := e.folder()
	if data, _ := os.ReadFile(filepath.Join(folder, "package", "bin", "grok")); !bytes.Equal(data, elf) {
		t.Fatalf("grok holds %q", data)
	}
	if _, err := os.Stat(filepath.Join(folder, "package", "bin", "grok.br")); err == nil {
		t.Error("grok.br stays")
	}
}

func TestInstallACmdMissingFromTheArchive(t *testing.T) {
	archive := zipOf(t, map[string][]byte{"other": elf})
	url := serve(t, served{"/a.zip": archive})
	e := entryWith("missing", Binary{Archive: url + "/a.zip", Sha256: sum256(archive), Cmd: "./agent"})
	if err := InstallEntry(e, nil); err == nil || !strings.Contains(err.Error(), "isn't in the archive") {
		t.Fatalf("got %v", err)
	}
}

func TestCatalog(t *testing.T) {
	want := []string{"claude", "codex", "antigravity", "grok", "muse", "vibe", "opencode"}
	got := []string{}
	for _, h := range Harnesses() {
		got = append(got, h.Id)
		if h.Name == "" || h.Version == "" || h.Subscription == "" {
			t.Errorf("%s: incomplete", h.Id)
		}
		for platform, b := range h.Distribution.Binary {
			if b.Sha256 == "" && b.Sha512 == "" {
				t.Errorf("%s %s: no checksum", h.Id, platform)
			}
			if !strings.HasPrefix(b.Archive, "https://") {
				t.Errorf("%s %s: %s", h.Id, platform, b.Archive)
			}
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("harnesses %v", got)
	}
	// every desktop runs Claude Code and OpenCode without Node
	for _, platform := range []string{"darwin-aarch64", "darwin-x86_64", "linux-aarch64", "linux-x86_64", "windows-x86_64", "windows-aarch64"} {
		for _, id := range []string{"claude", "opencode"} {
			h, _ := Harness(id)
			if _, ok := h.binaryFor(platform); !ok {
				t.Errorf("%s: no build for %s", id, platform)
			}
		}
		node, _ := tool("node")
		if _, ok := node.binaryFor(platform); !ok {
			t.Errorf("node: no build for %s", platform)
		}
	}
	if _, ok := Harness("nothing"); ok {
		t.Error("an unknown harness was found")
	}
}
