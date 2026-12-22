package packages

import (
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func integrityOf(b []byte) string {
	sum := sha512.Sum512(b)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

func mustTarball(content map[string]string) []byte {
	tb, err := createMockTarball(content)
	if err != nil {
		panic(err)
	}
	return tb
}

func serveTarball(t *testing.T, tb []byte) string {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(tb)
	}))
	t.Cleanup(ts.Close)
	origClient := httpClient
	httpClient = ts.Client()
	t.Cleanup(func() { httpClient = origClient })
	return ts.URL + "/p.tgz"
}

func TestIntegrity_Verified(t *testing.T) {
	tb := mustTarball(map[string]string{"package/index.js": "ok"})
	url := serveTarball(t, tb)
	sha1sum := sha1.Sum(tb)

	for name, integrity := range map[string]string{
		"sri":         integrityOf(tb),
		"shasum":      hex.EncodeToString(sha1sum[:]),
		"several":     "sha512-AAAA " + integrityOf(tb),
		"none":        "",
		"sri options": integrityOf(tb) + "?foo",
	} {
		dest := t.TempDir()
		if err := downloadAndExtract(nil, url, dest, "p", integrity, nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dest, "index.js")); string(b) != "ok" {
			t.Errorf("%s: index.js holds %q", name, b)
		}
	}
}

func TestIntegrity_MismatchRemovesThePackage(t *testing.T) {
	tb := mustTarball(map[string]string{"package/index.js": "tampered"})
	url := serveTarball(t, tb)
	other := integrityOf(mustTarball(map[string]string{"package/index.js": "original"}))

	dest := filepath.Join(t.TempDir(), "p")
	err := downloadAndExtract(nil, url, dest, "p", other, nil)
	if err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("the tampered package stays on disk")
	}

	if err := downloadAndExtract(nil, url, t.TempDir(), "p", "md5-AAAA", nil); err == nil {
		t.Fatal("an integrity that can't be checked passed")
	}
}

func TestIntegrity_InstallFailsOnAMismatch(t *testing.T) {
	reg := newReifyRegistry(t)
	dir := t.TempDir()
	dep := reg.dep("a", "1.0.0")
	dep.Integrity = integrityOf([]byte("something else"))
	writeLock(t, dir, map[string]LockDependency{"node_modules/a": dep})
	if err := installLocked(t, dir); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "a", "index.js")); err == nil {
		t.Fatal("the package was installed")
	}
}

func TestExtract_KeepsExecutables(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no executable bit")
	}
	var tb []byte
	{
		tb = mustTarballModes(map[string]int64{"package/bin/tool": 0o755, "package/index.js": 0o644})
	}
	url := serveTarball(t, tb)
	dest := t.TempDir()
	if err := downloadAndExtract(nil, url, dest, "p", integrityOf(tb), nil); err != nil {
		t.Fatal(err)
	}
	tool, _ := os.Stat(filepath.Join(dest, "bin", "tool"))
	index, _ := os.Stat(filepath.Join(dest, "index.js"))
	if tool.Mode()&0o111 == 0 {
		t.Errorf("bin/tool is %v", tool.Mode())
	}
	if index.Mode()&0o111 != 0 {
		t.Errorf("index.js is %v", index.Mode())
	}
}

func TestNpmAlias(t *testing.T) {
	for spec, want := range map[string][2]string{
		"npm:@openai/codex@0.179.0-linux-x64": {"@openai/codex", "0.179.0-linux-x64"},
		"npm:lodash@^4":                       {"lodash", "^4"},
		"npm:lodash":                          {"lodash", "latest"},
		"npm:@scope/name":                     {"@scope/name", "latest"},
	} {
		name, r, ok := npmAlias(spec)
		if !ok || name != want[0] || r != want[1] {
			t.Errorf("%s: %q %q %v", spec, name, r, ok)
		}
	}
	if _, _, ok := npmAlias("^1.0.0"); ok {
		t.Error("a range read as an alias")
	}
}

// An alias installs the real package in the alias's folder, locked with the
// real name, as npm (how @openai/codex ships its native binaries)
func TestInstall_Alias(t *testing.T) {
	real := mustTarball(map[string]string{"package/index.js": "real 2.0.0"})
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/real-pkg":
			json.NewEncoder(w).Encode(PackageMetadata{
				Name:     "real-pkg",
				DistTags: map[string]string{"latest": "2.0.0"},
				Versions: map[string]PackageVersion{"2.0.0": {
					Name: "real-pkg", Version: "2.0.0",
					Dist: PackageDist{Tarball: ts.URL + "/real-pkg-2.0.0.tgz", Integrity: integrityOf(real)},
				}},
			})
		case "/real-pkg-2.0.0.tgz":
			w.Write(real)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	origUrl, origClient := registryBaseUrl, httpClient
	registryBaseUrl, httpClient = ts.URL+"/", ts.Client()
	defer func() { registryBaseUrl, httpClient = origUrl, origClient }()

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"app","dependencies":{"my-alias":"npm:real-pkg@^2.0.0"}}`), 0o644)
	var failure string
	install(nil, dir, nil, false, 5, false, func(p Progress) {
		if p.Stage == "Error" {
			failure = p.Error
		}
	})
	if failure != "" {
		t.Fatal(failure)
	}
	if got := readIndex(t, dir, "node_modules/my-alias"); got != "real 2.0.0" {
		t.Fatalf("node_modules/my-alias holds %q", got)
	}
	var lock PackageLock
	b, _ := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	json.Unmarshal(b, &lock)
	entry := lock.Packages["node_modules/my-alias"]
	if entry.Name != "real-pkg" || entry.Version != "2.0.0" {
		t.Fatalf("locked as %+v", entry)
	}

	// installed again from the lockfile: nothing changes
	install(nil, dir, nil, false, 5, false, func(p Progress) {
		if p.Stage == "Error" {
			failure = p.Error
		}
	})
	if failure != "" || readIndex(t, dir, "node_modules/my-alias") != "real 2.0.0" {
		t.Fatalf("second install: %q", failure)
	}
}

// package.json's os and cpu use Node's names: win32, x64, ia32
func TestPlatformUsesNodeNames(t *testing.T) {
	os := nodeName(nodeOS, runtime.GOOS)
	cpu := nodeName(nodeCPU, runtime.GOARCH)
	if !isPlatformSupported([]string{os}, []string{cpu}) {
		t.Fatalf("%s %s refused on itself", os, cpu)
	}
	if runtime.GOOS == "windows" && !isPlatformSupported([]string{"win32"}, nil) {
		t.Fatal("win32 refused on Windows")
	}
	if runtime.GOARCH == "amd64" && !isPlatformSupported(nil, []string{"x64"}) {
		t.Fatal("x64 refused on amd64")
	}
	if isPlatformSupported([]string{"aix"}, nil) || isPlatformSupported(nil, []string{"!" + cpu}) {
		t.Fatal("another platform accepted")
	}
}

// InstallInto leaves the optional dependencies out: neither fetched nor locked
func TestInstallInto_OmitsOptional(t *testing.T) {
	files := map[string][]byte{}
	var ts *httptest.Server
	version := func(name string, dependencies, optional map[string]string) PackageMetadata {
		files["/"+name+".tgz"] = mustTarball(map[string]string{"package/index.js": name})
		return PackageMetadata{Name: name, DistTags: map[string]string{"latest": "1.0.0"}, Versions: map[string]PackageVersion{"1.0.0": {
			Name: name, Version: "1.0.0", Dependencies: dependencies, OptionalDependencies: optional,
			Dist: PackageDist{Tarball: ts.URL + "/" + name + ".tgz", Integrity: integrityOf(files["/"+name+".tgz"])},
		}}}
	}
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/adapter":
			// as npm publishes them, the optional ones in both
			json.NewEncoder(w).Encode(version("adapter", map[string]string{"lib": "^1.0.0", "native": "1.0.0"}, map[string]string{"native": "1.0.0"}))
		case "/lib":
			json.NewEncoder(w).Encode(version("lib", nil, map[string]string{"native": "1.0.0"}))
		case "/adapter.tgz", "/lib.tgz":
			w.Write(files[r.URL.Path])
		default:
			t.Errorf("%s was asked for", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	origUrl, origClient := registryBaseUrl, httpClient
	registryBaseUrl, httpClient = ts.URL+"/", ts.Client()
	defer func() { registryBaseUrl, httpClient = origUrl, origClient }()

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"app"}`), 0o644)
	if err := InstallInto(dir, []string{"adapter@1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if readIndex(t, dir, "node_modules/adapter") != "adapter" || readIndex(t, dir, "node_modules/lib") != "lib" {
		t.Error("a dependency is missing")
	}
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "native")); err == nil {
		t.Error("the optional dependency is installed")
	}
}
