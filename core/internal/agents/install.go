package agents

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"fullstackedorg/fullstacked/internal/packages"
	"fullstackedorg/fullstacked/internal/process"

	"github.com/andybalholm/brotli"
)

type InstallProgress struct {
	Id string `json:"id"`
	// download, extract, npm, done
	Stage string `json:"stage"`
	// 0 to 1 while downloading
	Progress float64 `json:"progress,omitempty"`
}

// what an installed entry runs, written last in its folder: an entry without
// it was never fully installed
type installed struct {
	Version string `json:"version"`
	// relative to the entry's folder
	Cmd string `json:"cmd"`
	// run by the Node tool (npx entries)
	Node bool `json:"node,omitempty"`
}

const installedFile = "fullstacked-installed.json"

var httpClient = http.DefaultClient

var installing sync.Map // id → *sync.Mutex

// InstallEntry installs the entry for this platform into its tools folder,
// checked against the catalog's checksum (npm packages against their
// integrity), and Node first for an npm entry. Installed entries are kept.
func InstallEntry(e Entry, onProgress func(InstallProgress)) error {
	if onProgress == nil {
		onProgress = func(InstallProgress) {}
	}
	lock, _ := installing.LoadOrStore(e.Id, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()

	if IsInstalled(e) {
		return nil
	}
	folder, err := e.folder()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(folder), 0o755); err != nil {
		return err
	}

	// built aside, then moved in place whole
	tmp, err := os.MkdirTemp(filepath.Dir(folder), "."+e.Version+".")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	var done installed
	if e.Distribution.Npx != nil {
		done, err = installNpx(e, tmp, onProgress)
	} else {
		done, err = installBinary(e, tmp, onProgress)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", e, err)
	}
	done.Version = e.Version
	data, _ := json.Marshal(done)
	if err := os.WriteFile(filepath.Join(tmp, installedFile), data, 0o644); err != nil {
		return err
	}

	// a folder left by an install that didn't finish
	os.RemoveAll(folder)
	if err := os.Rename(tmp, folder); err != nil {
		return err
	}
	onProgress(InstallProgress{Id: e.Id, Stage: "done"})
	return nil
}

func IsInstalled(e Entry) bool {
	_, err := readInstalled(e)
	return err == nil
}

func readInstalled(e Entry) (installed, error) {
	var done installed
	folder, err := e.folder()
	if err != nil {
		return done, err
	}
	data, err := os.ReadFile(filepath.Join(folder, installedFile))
	if err != nil {
		return done, err
	}
	if err := json.Unmarshal(data, &done); err != nil || done.Version != e.Version || done.Cmd == "" {
		return done, errors.New("not installed")
	}
	return done, nil
}

// Command is what runs a harness, with the catalog's arguments and
// environment: the user's own install on PATH, else the tools folder's
func Command(e Entry) (process.Spec, error) {
	done := installed{}
	cmd, found := onPath(e)
	if !found {
		var err error
		if done, err = readInstalled(e); err != nil {
			return process.Spec{}, fmt.Errorf("%s is not installed (%s)", e.Name, e.Install)
		}
		folder, _ := e.folder()
		cmd = filepath.Join(folder, filepath.FromSlash(done.Cmd))
	}

	env := map[string]string{}
	args := []string{}
	if e.Distribution.Npx != nil {
		args = append(args, e.Distribution.Npx.Args...)
		for k, v := range e.Distribution.Npx.Env {
			env[k] = v
		}
	} else if b, ok := e.binaryFor(Platform()); ok {
		args = append(args, b.Args...)
		for k, v := range b.Env {
			env[k] = v
		}
	}
	for k, v := range e.Env {
		env[k] = v
	}
	spec := process.Spec{Path: cmd, Args: args}
	for k, v := range env {
		spec.Env = append(spec.Env, k+"="+v)
	}

	if done.Node {
		node, _ := tool("node")
		nodeSpec, err := Command(node)
		if err != nil {
			return process.Spec{}, err
		}
		spec.Args = append([]string{cmd}, spec.Args...)
		spec.Path = nodeSpec.Path
	}
	return spec, nil
}

func onPath(e Entry) (string, bool) {
	for _, command := range e.Command {
		if path, err := exec.LookPath(command); err == nil && filepath.IsAbs(path) {
			return path, true
		}
	}
	return "", false
}

func installBinary(e Entry, dir string, onProgress func(InstallProgress)) (installed, error) {
	b, ok := e.binaryFor(Platform())
	if !ok {
		return installed{}, fmt.Errorf("no build for %s (only %s)", Platform(), strings.Join(e.Platforms(), ", "))
	}
	cmd, err := inside(dir, b.Cmd)
	if err != nil {
		return installed{}, err
	}

	download := filepath.Join(dir, ".download")
	if err := fetch(b, download, func(p float64) {
		onProgress(InstallProgress{Id: e.Id, Stage: "download", Progress: p})
	}); err != nil {
		return installed{}, err
	}
	onProgress(InstallProgress{Id: e.Id, Stage: "extract"})

	switch archiveKind(b.Archive) {
	case "zip":
		err = extractZip(download, dir)
	case "tar.gz":
		err = extractTarGz(download, dir)
	default:
		// the executable itself
		if err = os.MkdirAll(filepath.Dir(cmd), 0o755); err == nil {
			err = os.Rename(download, cmd)
		}
	}
	os.Remove(download)
	if err != nil {
		return installed{}, err
	}

	if b.Brotli != "" {
		compressed, err := inside(dir, b.Brotli)
		if err != nil {
			return installed{}, err
		}
		if err := unbrotli(compressed, strings.TrimSuffix(compressed, ".br")); err != nil {
			return installed{}, err
		}
	}

	info, err := os.Stat(cmd)
	if err != nil || info.IsDir() {
		return installed{}, fmt.Errorf("%s isn't in the archive", b.Cmd)
	}
	if err := os.Chmod(cmd, 0o755); err != nil {
		return installed{}, err
	}
	rel, _ := filepath.Rel(dir, cmd)
	return installed{Cmd: filepath.ToSlash(rel)}, nil
}

func installNpx(e Entry, dir string, onProgress func(InstallProgress)) (installed, error) {
	node, ok := tool("node")
	if !ok {
		return installed{}, errors.New("no Node in the catalog")
	}
	if err := InstallEntry(node, func(p InstallProgress) {
		onProgress(InstallProgress{Id: e.Id, Stage: p.Stage, Progress: p.Progress})
	}); err != nil {
		return installed{}, err
	}

	onProgress(InstallProgress{Id: e.Id, Stage: "npm"})
	name, _ := splitPackage(e.Distribution.Npx.Package)
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"fullstacked-tool","private":true}`), 0o644)
	if err := packages.InstallInto(dir, []string{e.Distribution.Npx.Package}, nil); err != nil {
		return installed{}, err
	}

	// the package's bin: its only one, or the one named after it
	var pkg struct {
		Bin json.RawMessage `json:"bin"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "node_modules", filepath.FromSlash(name), "package.json"))
	if err != nil {
		return installed{}, err
	}
	json.Unmarshal(data, &pkg)
	bin := ""
	var single string
	var several map[string]string
	if json.Unmarshal(pkg.Bin, &single) == nil {
		bin = single
	} else if json.Unmarshal(pkg.Bin, &several) == nil {
		if b, ok := several[path.Base(name)]; ok {
			bin = b
		} else if len(several) == 1 {
			for _, b := range several {
				bin = b
			}
		}
	}
	if bin == "" {
		return installed{}, fmt.Errorf("%s has no bin to run", name)
	}
	cmd := path.Join("node_modules", name, path.Clean(bin))
	if _, err := inside(dir, cmd); err != nil {
		return installed{}, err
	}
	return installed{Cmd: cmd, Node: true}, nil
}

// "@scope/name@1.2.3" → "@scope/name", "1.2.3"
func splitPackage(spec string) (string, string) {
	at := strings.LastIndex(spec, "@")
	if at <= 0 {
		return spec, ""
	}
	return spec[:at], spec[at+1:]
}

func archiveKind(archive string) string {
	u, err := url.Parse(archive)
	p := archive
	if err == nil {
		p = u.Path
	}
	switch {
	case strings.HasSuffix(p, ".zip"):
		return "zip"
	case strings.HasSuffix(p, ".tar.gz"), strings.HasSuffix(p, ".tgz"):
		return "tar.gz"
	}
	return ""
}

// fetch downloads the archive to file, checked against its checksum: a
// catalog entry without one is refused
func fetch(b Binary, file string, onProgress func(float64)) error {
	var h hash.Hash
	var want string
	switch {
	case b.Sha512 != "":
		h, want = sha512.New(), b.Sha512
	case b.Sha256 != "":
		h, want = sha256.New(), b.Sha256
	default:
		return errors.New("no checksum in the catalog")
	}
	expected, err := hex.DecodeString(want)
	if err != nil {
		return err
	}

	response, err := httpClient.Get(b.Archive)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", b.Archive, response.Status)
	}

	out, err := os.Create(file)
	if err != nil {
		return err
	}
	reader := &progressReader{r: response.Body, total: response.ContentLength, onProgress: onProgress}
	_, err = io.Copy(io.MultiWriter(out, h), reader)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(h.Sum(nil), expected) != 1 {
		os.Remove(file)
		return fmt.Errorf("%s doesn't match its checksum", b.Archive)
	}
	return nil
}

type progressReader struct {
	r          io.Reader
	read       int64
	total      int64
	last       float64
	onProgress func(float64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	if p.total > 0 {
		progress := float64(p.read) / float64(p.total)
		// every percent
		if progress-p.last >= 0.01 || progress == 1 {
			p.last = progress
			p.onProgress(progress)
		}
	}
	return n, err
}

// inside joins name to dir, refusing a name that leaves it
func inside(dir, name string) (string, error) {
	clean := filepath.Join(dir, filepath.FromSlash(name))
	rel, err := filepath.Rel(dir, clean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(name) {
		return "", fmt.Errorf("%s is outside of the archive", name)
	}
	return clean, nil
}

func extractZip(file, dir string) error {
	archive, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer archive.Close()
	for _, f := range archive.File {
		target, err := inside(dir, f.Name)
		if err != nil {
			return err
		}
		mode := f.Mode()
		if mode.IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if mode&os.ModeSymlink != 0 {
			return fmt.Errorf("%s: links aren't extracted from zips", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		err = writeFile(target, r, mode.Perm()&0o111 != 0)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func extractTarGz(file, dir string) error {
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	defer gz.Close()

	archive := tar.NewReader(gz)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := inside(dir, header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0o755)
		case tar.TypeReg:
			if err = os.MkdirAll(filepath.Dir(target), 0o755); err == nil {
				err = writeFile(target, archive, header.Mode&0o111 != 0)
			}
		case tar.TypeSymlink:
			// links within the archive only (Node's bin/npm)
			linked := filepath.Join(filepath.Dir(target), filepath.FromSlash(header.Linkname))
			if _, err = inside(dir, mustRel(dir, linked)); err == nil && !filepath.IsAbs(header.Linkname) {
				if err = os.MkdirAll(filepath.Dir(target), 0o755); err == nil {
					err = os.Symlink(header.Linkname, target)
				}
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", header.Name, err)
		}
	}
}

func mustRel(dir, target string) string {
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return ".."
	}
	return filepath.ToSlash(rel)
}

// writeFile writes an extracted file: executable when the archive says so,
// or when it is a program (zips made without Unix modes lose them: Claude
// Code's inner binary)
func writeFile(target string, r io.Reader, executable bool) error {
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	head := make([]byte, 4)
	n, _ := io.ReadFull(r, head)
	head = head[:n]
	if _, err := out.Write(head); err == nil {
		_, err = io.Copy(out, r)
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if executable || isProgram(head) {
		return os.Chmod(target, 0o755)
	}
	return nil
}

func isProgram(head []byte) bool {
	for _, magic := range [][]byte{
		{0x7f, 'E', 'L', 'F'},
		{0xcf, 0xfa, 0xed, 0xfe}, // Mach-O 64-bit
		{0xce, 0xfa, 0xed, 0xfe}, // Mach-O 32-bit
		{0xca, 0xfe, 0xba, 0xbe}, // Mach-O universal
	} {
		if bytes.HasPrefix(head, magic) {
			return true
		}
	}
	return false
}

func unbrotli(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := writeFile(to, brotli.NewReader(in), true); err != nil {
		return err
	}
	in.Close()
	return os.Remove(from)
}
