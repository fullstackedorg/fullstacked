package git

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"fullstackedorg/fullstacked/types"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
)

func lfsPointerOf(content string) lfsPointer {
	hash := sha256.Sum256([]byte(content))
	return lfsPointer{Oid: hex.EncodeToString(hash[:]), Size: int64(len(content))}
}

// fakeLFSServer implements the batch API and basic transfers, from
// another path than the batch, with a header the transfers must carry
type fakeLFSServer struct {
	*httptest.Server
	mutex     sync.Mutex
	objects   map[string]string
	downloads int
	uploads   int
	verified  int
	// basic auth required for the batch and the transfers, which then
	// come from the same host without headers, like a private repository
	auth string
}

func (s *fakeLFSServer) authorized(r *http.Request) bool {
	if s.auth == "" {
		return r.URL.Path == "/repo.git/info/lfs/objects/batch" || r.Header.Get("X-Transfer-Token") == "secret"
	}
	username, password, ok := r.BasicAuth()
	return ok && username+":"+password == s.auth
}

func newFakeLFSServer(t *testing.T) *fakeLFSServer {
	t.Helper()
	server := &fakeLFSServer{objects: map[string]string{}}
	mux := http.NewServeMux()

	action := func(href string) map[string]any {
		if server.auth != "" {
			return map[string]any{"href": href}
		}
		return map[string]any{"href": href, "header": map[string]string{"X-Transfer-Token": "secret"}}
	}

	mux.HandleFunc("POST /repo.git/info/lfs/objects/batch", func(w http.ResponseWriter, r *http.Request) {
		if !server.authorized(r) {
			http.Error(w, "credentials required", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Accept") != lfsMediaType {
			http.Error(w, "wrong accept header", http.StatusNotAcceptable)
			return
		}
		request := lfsBatchRequest{}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "bad batch", http.StatusBadRequest)
			return
		}

		objects := []map[string]any{}
		server.mutex.Lock()
		for _, object := range request.Objects {
			entry := map[string]any{"oid": object.Oid, "size": object.Size}
			_, stored := server.objects[object.Oid]
			switch {
			case request.Operation == "download" && stored:
				entry["actions"] = map[string]any{"download": action(server.URL + "/storage/" + object.Oid)}
			case request.Operation == "download":
				entry["error"] = map[string]any{"code": 404, "message": "Object does not exist"}
			case request.Operation == "upload" && !stored:
				entry["actions"] = map[string]any{
					"upload": action(server.URL + "/storage/" + object.Oid),
					"verify": action(server.URL + "/verify"),
				}
			}
			objects = append(objects, entry)
		}
		server.mutex.Unlock()

		w.Header().Set("Content-Type", lfsMediaType)
		json.NewEncoder(w).Encode(map[string]any{"objects": objects})
	})

	mux.HandleFunc("GET /storage/{oid}", func(w http.ResponseWriter, r *http.Request) {
		if !server.authorized(r) {
			http.Error(w, "credentials required", http.StatusUnauthorized)
			return
		}
		server.mutex.Lock()
		content, ok := server.objects[r.PathValue("oid")]
		if ok {
			server.downloads++
		}
		server.mutex.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(content))
	})

	mux.HandleFunc("PUT /storage/{oid}", func(w http.ResponseWriter, r *http.Request) {
		if !server.authorized(r) {
			http.Error(w, "credentials required", http.StatusUnauthorized)
			return
		}
		content, err := io.ReadAll(r.Body)
		if err != nil || int64(len(content)) != r.ContentLength || lfsPointerOf(string(content)).Oid != r.PathValue("oid") {
			http.Error(w, "content does not match its oid", http.StatusUnprocessableEntity)
			return
		}
		server.mutex.Lock()
		server.objects[r.PathValue("oid")] = string(content)
		server.uploads++
		server.mutex.Unlock()
	})

	mux.HandleFunc("POST /verify", func(w http.ResponseWriter, r *http.Request) {
		pointer := lfsPointer{}
		if !server.authorized(r) || json.NewDecoder(r.Body).Decode(&pointer) != nil {
			http.Error(w, "bad verify", http.StatusBadRequest)
			return
		}
		server.mutex.Lock()
		defer server.mutex.Unlock()
		if content, ok := server.objects[pointer.Oid]; !ok || int64(len(content)) != pointer.Size {
			http.Error(w, "not uploaded", http.StatusNotFound)
			return
		}
		server.verified++
	})

	server.Server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func (s *fakeLFSServer) add(content string) lfsPointer {
	pointer := lfsPointerOf(content)
	s.mutex.Lock()
	s.objects[pointer.Oid] = content
	s.mutex.Unlock()
	return pointer
}

func (s *fakeLFSServer) has(content string) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	_, ok := s.objects[lfsPointerOf(content).Oid]
	return ok
}

func (s *fakeLFSServer) downloadCount() int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.downloads
}

func (s *fakeLFSServer) uploadCount() int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.uploads
}

// commitFiles commits the files as given: LFS files are committed as
// their pointer, like git-lfs does
func commitFiles(t *testing.T, repo *git.Repository, dir string, files map[string]string) plumbing.Hash {
	t.Helper()
	w, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Add(name); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := w.Commit("commit", &git.CommitOptions{Author: testSignature})
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// lfsRemote makes a bare remote holding an LFS repository, and the
// author's clone to push more commits from
func lfsRemote(t *testing.T, server *fakeLFSServer, model string) (remoteDir string, authorRepo *git.Repository, authorDir string, first plumbing.Hash) {
	t.Helper()
	remoteDir = t.TempDir()
	if _, err := git.PlainInit(remoteDir, true); err != nil {
		t.Fatal(err)
	}
	authorDir = t.TempDir()
	authorRepo, err := git.PlainInit(authorDir, false)
	if err != nil {
		t.Fatal(err)
	}
	first = commitFiles(t, authorRepo, authorDir, map[string]string{
		".gitattributes":      "*.bin filter=lfs diff=lfs merge=lfs -text\n",
		".lfsconfig":          "[lfs]\n\turl = " + server.URL + "/repo.git/info/lfs\n",
		"assets/model.bin":    string(lfsPointerOf(model).bytes()),
		"readme.txt":          "not in lfs\n",
		"assets/notes.bin.md": "not in lfs either\n",
	})
	if _, err := authorRepo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{remoteDir}}); err != nil {
		t.Fatal(err)
	}
	if err := authorRepo.Push(&git.PushOptions{RemoteName: "origin"}); err != nil {
		t.Fatal(err)
	}
	return remoteDir, authorRepo, authorDir, first
}

func readTestFile(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func assertClean(t *testing.T, dir string) {
	t.Helper()
	s, err := status(nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Staged) > 0 || len(s.Unstaged) > 0 || len(s.Untracked) > 0 {
		t.Errorf("worktree is not clean: staged %v, unstaged %v, untracked %v", s.Staged, s.Unstaged, s.Untracked)
	}
}

func TestLFSPointer(t *testing.T) {
	pointer := lfsPointerOf("hello")
	parsed, ok := parseLFSPointer(pointer.bytes())
	if !ok || parsed != pointer {
		t.Fatalf("pointer round trip: got %v %v, want %v", parsed, ok, pointer)
	}
	if lfsPointerSize(pointer.Size) != int64(len(pointer.bytes())) {
		t.Errorf("lfsPointerSize(%d) = %d, want %d", pointer.Size, lfsPointerSize(pointer.Size), len(pointer.bytes()))
	}
	for _, notPointer := range []string{
		"",
		"hello",
		"version https://git-lfs.github.com/spec/v1\noid sha256:abc\nsize 5\n",
		"version https://git-lfs.github.com/spec/v1\noid sha256:" + pointer.Oid + "\nsize -1\n",
		"version https://git-lfs.github.com/spec/v1\next-0-foo sha256:" + pointer.Oid + "\noid sha256:" + pointer.Oid + "\nsize 5\n",
	} {
		if _, ok := parseLFSPointer([]byte(notPointer)); ok {
			t.Errorf("parsed %q as a pointer", notPointer)
		}
	}
}

func TestLFSEndpointFromRemote(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/owner/repo":          "https://github.com/owner/repo.git/info/lfs",
		"https://github.com/owner/repo.git":      "https://github.com/owner/repo.git/info/lfs",
		"https://github.com/owner/repo/":         "https://github.com/owner/repo.git/info/lfs",
		"http://localhost:8080/repo.git":         "http://localhost:8080/repo.git/info/lfs",
		"git@github.com:owner/repo.git":          "https://github.com/owner/repo.git/info/lfs",
		"ssh://git@gitlab.com:2222/group/r.git":  "https://gitlab.com/group/r.git/info/lfs",
		"/home/user/repo.git":                    "",
		"file:///home/user/repo.git":             "",
		"https://github.com":                     "",
		"https://user:token@git.example.com/o/r": "https://user:token@git.example.com/o/r.git/info/lfs",
	} {
		got, ok := lfsEndpointFromRemote(remote)
		if want == "" && ok {
			t.Errorf("%s: got endpoint %s, want none", remote, got)
		} else if want != "" && got != want {
			t.Errorf("%s: got %q, want %q", remote, got, want)
		}
	}
}

// A repository whose .gitattributes do not use LFS is opened without the filter
func TestLFSNotUsed(t *testing.T) {
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	commitFiles(t, repo, dir, map[string]string{".gitattributes": "*.txt text\n", "a.txt": "a"})

	opened, err := openRepository(nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	if lfsOf(opened) != nil {
		t.Errorf("repository without LFS opened with the LFS filter")
	}
}

// Clone, pull and checkout replace pointers with content, status stays
// clean, and changed LFS files cannot be staged.
func TestLFSDownload(t *testing.T) {
	server := newFakeLFSServer(t)
	v1, v2 := "model v1 "+strings.Repeat("x", 4096), "model v2 "+strings.Repeat("y", 8192)
	server.add(v1)
	remoteDir, authorRepo, authorDir, first := lfsRemote(t, server, v1)

	localDir := filepath.Join(t.TempDir(), "clone")
	ctx, stream := mockStreamContext(t, localDir)
	model := filepath.Join(localDir, "assets", "model.bin")

	s, err := clone(ctx, remoteDir, localDir, "", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("clone: %v", err)
	}
	if got := readTestFile(t, model); got != v1 {
		t.Fatalf("after clone model.bin is %.60q, want v1", got)
	}
	if got := readTestFile(t, filepath.Join(localDir, "readme.txt")); got != "not in lfs\n" {
		t.Errorf("readme.txt is %q", got)
	}
	assertClean(t, localDir)

	// pull a new version
	server.add(v2)
	commitFiles(t, authorRepo, authorDir, map[string]string{"assets/model.bin": string(lfsPointerOf(v2).bytes())})
	if err := authorRepo.Push(&git.PushOptions{RemoteName: "origin"}); err != nil {
		t.Fatal(err)
	}
	s, err = pull(ctx, localDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if got := readTestFile(t, model); got != v2 {
		t.Fatalf("after pull model.bin is %.60q, want v2", got)
	}
	assertClean(t, localDir)

	// back to the first commit: v1 is in the local store already
	downloads := server.downloadCount()
	s, _ = checkout(ctx, localDir, first.String(), false, "")
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("checkout %s: %v", first, err)
	}
	if got := readTestFile(t, model); got != v1 {
		t.Fatalf("after checkout of the first commit model.bin is %.60q, want v1", got)
	}
	if server.downloadCount() != downloads {
		t.Errorf("checkout downloaded an object already stored")
	}
	assertClean(t, localDir)

	s, _ = checkout(ctx, localDir, "master", false, "")
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("checkout master: %v", err)
	}
	if got := readTestFile(t, model); got != v2 {
		t.Fatalf("after checkout of master model.bin is %.60q, want v2", got)
	}
	assertClean(t, localDir)

	// a changed LFS file is reported, and adds as its pointer, with its
	// content kept in the local store for push
	if err := os.WriteFile(model, []byte("local change"), 0644); err != nil {
		t.Fatal(err)
	}
	st, err := status(nil, localDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Unstaged["modified"]) != 1 || st.Unstaged["modified"][0] != "assets/model.bin" {
		t.Errorf("status of a changed LFS file: %v", st.Unstaged)
	}
	if err := add(nil, localDir, "assets"); err != nil {
		t.Fatalf("add of a changed LFS file: %v", err)
	}
	st, _ = status(nil, localDir)
	if len(st.Staged["modified"]) != 1 || len(st.Unstaged) != 0 {
		t.Errorf("after add: staged %v, unstaged %v", st.Staged, st.Unstaged)
	}
	if !lfsStoreOf(t, localDir).has(lfsPointerOf("local change")) {
		t.Errorf("add did not keep the content in the local store")
	}
	// a file outside LFS still adds
	if err := os.WriteFile(filepath.Join(localDir, "readme.txt"), []byte("changed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := add(nil, localDir, "readme.txt"); err != nil {
		t.Errorf("add of a file outside LFS: %v", err)
	}

	// a hard reset brings the content back
	if err := reset(ctx, localDir, true, nil); err != nil {
		t.Fatalf("reset --hard: %v", err)
	}
	if got := readTestFile(t, model); got != v2 {
		t.Fatalf("after reset model.bin is %.60q, want v2", got)
	}
	assertClean(t, localDir)

	// the content of a downloaded version can be staged
	if err := os.WriteFile(model, []byte(v1), 0644); err != nil {
		t.Fatal(err)
	}
	if err := add(nil, localDir, "assets/model.bin"); err != nil {
		t.Errorf("add of a downloaded version: %v", err)
	}
	st, _ = status(nil, localDir)
	if len(st.Staged["modified"]) != 1 {
		t.Errorf("staged after adding v1 back: %v", st.Staged)
	}

	// restore brings the HEAD version back, unstaged
	if err := restore(ctx, localDir, []string{"assets/model.bin"}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := readTestFile(t, model); got != v2 {
		t.Fatalf("after restore model.bin is %.60q, want v2", got)
	}
	assertClean(t, localDir)
}

// An object the server lacks leaves its pointer and fails the clone, which
// stays; a later pull downloads it.
func TestLFSMissingObject(t *testing.T) {
	server := newFakeLFSServer(t)
	content := "not uploaded yet"
	remoteDir, _, _, _ := lfsRemote(t, server, content)

	localDir := filepath.Join(t.TempDir(), "clone")
	ctx, stream := mockStreamContext(t, localDir)
	model := filepath.Join(localDir, "assets", "model.bin")

	s, err := clone(ctx, remoteDir, localDir, "", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	err = runStream(t, ctx, stream, s)
	if err == nil || !strings.Contains(err.Error(), "assets/model.bin") || !strings.Contains(err.Error(), "Object does not exist") {
		t.Fatalf("clone with a missing LFS object: got %v", err)
	}
	if got := readTestFile(t, model); got != string(lfsPointerOf(content).bytes()) {
		t.Fatalf("model.bin is %q, want its pointer", got)
	}
	assertClean(t, localDir)

	server.add(content)
	s, err = pull(ctx, localDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if got := readTestFile(t, model); got != content {
		t.Fatalf("after pull model.bin is %q, want its content", got)
	}
	assertClean(t, localDir)
}

// A private LFS server gets the credentials cached for its host, for the
// batch and for downloads it serves itself.
func TestLFSPrivateServer(t *testing.T) {
	server := newFakeLFSServer(t)
	server.auth = "user:token"
	content := "private model"
	server.add(content)
	remoteDir, _, _, _ := lfsRemote(t, server, content)

	localDir := filepath.Join(t.TempDir(), "clone")
	ctx, stream := mockStreamContext(t, localDir)
	model := filepath.Join(localDir, "assets", "model.bin")

	// without credentials: none saved, and no git-auth plugin to ask
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AppData", t.TempDir())
	s, err := clone(ctx, remoteDir, localDir, "", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("clone from a private LFS server without credentials: got %v", err)
	}
	if got := readTestFile(t, model); got != string(lfsPointerOf(content).bytes()) {
		t.Fatalf("model.bin is %q, want its pointer", got)
	}

	// credentials cached for the host, as a git operation leaves them
	serverUrl, _ := url.Parse(server.URL)
	ctx.GitAuths = map[string]*types.GitAuth{serverUrl.Host: {Username: "user", Password: "token"}}
	ctx.GitAuthsMutex = &sync.Mutex{}

	s, err = pull(ctx, localDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("pull with credentials: %v", err)
	}
	if got := readTestFile(t, model); got != content {
		t.Fatalf("after pull model.bin is %q, want its content", got)
	}
	assertClean(t, localDir)

	// uploads to the same host carry the credentials too
	changed := "private model v2"
	if err := os.WriteFile(model, []byte(changed), 0644); err != nil {
		t.Fatal(err)
	}
	if err := add(nil, localDir, "."); err != nil {
		t.Fatal(err)
	}
	if _, err := commit(nil, localDir, "v2", GitAuthor{Name: "Test", Email: "test@example.com"}); err != nil {
		t.Fatal(err)
	}
	s, _ = push(ctx, localDir, "", "")
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("push with credentials: %v", err)
	}
	if !server.has(changed) {
		t.Errorf("push did not upload to the private server")
	}
}

func lfsStoreOf(t *testing.T, dir string) lfsStore {
	t.Helper()
	repository, err := openRepository(nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	lfs := lfsOf(repository)
	if lfs == nil {
		t.Fatalf("%s opened without the LFS filter", dir)
	}
	return lfs.store
}

// headFile reads a file of the HEAD commit of a repository as committed
func headFile(t *testing.T, dir string, name string) string {
	t.Helper()
	repository, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	head, err := repository.Head()
	if err != nil {
		t.Fatal(err)
	}
	commit, err := repository.CommitObject(head.Hash())
	if err != nil {
		t.Fatal(err)
	}
	file, err := commit.File(name)
	if err != nil {
		t.Fatal(err)
	}
	content, err := file.Contents()
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// Changed and new LFS files commit as pointers, push uploads their
// content first, and another clone downloads it.
func TestLFSUpload(t *testing.T) {
	server := newFakeLFSServer(t)
	v1 := "model v1"
	server.add(v1)
	remoteDir, _, _, _ := lfsRemote(t, server, v1)

	localDir := filepath.Join(t.TempDir(), "clone")
	ctx, stream := mockStreamContext(t, localDir)
	s, _ := clone(ctx, remoteDir, localDir, "", nil, false)
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("clone: %v", err)
	}

	v2, added := "model v2 "+strings.Repeat("z", 2048), "a new lfs file"
	if err := os.WriteFile(filepath.Join(localDir, "assets", "model.bin"), []byte(v2), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "assets", "new.bin"), []byte(added), 0755); err != nil {
		t.Fatal(err)
	}
	if err := add(nil, localDir, "."); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := commit(nil, localDir, "lfs changes", GitAuthor{Name: "Test", Email: "test@example.com"}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	assertClean(t, localDir)
	for name, content := range map[string]string{"assets/model.bin": v2, "assets/new.bin": added} {
		if got := headFile(t, localDir, name); got != string(lfsPointerOf(content).bytes()) {
			t.Errorf("%s is committed as %.60q, want its pointer", name, got)
		}
	}

	s, err := push(ctx, localDir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("push: %v", err)
	}
	if !server.has(v2) || !server.has(added) || server.uploadCount() != 2 || server.verified != 2 {
		t.Errorf("after push: server has v2 %v, new %v, %d uploads, %d verified, want both, 2 and 2",
			server.has(v2), server.has(added), server.uploadCount(), server.verified)
	}
	if got := headFile(t, remoteDir, "assets/new.bin"); got != string(lfsPointerOf(added).bytes()) {
		t.Errorf("remote has new.bin as %.60q, want its pointer", got)
	}

	// nothing new: nothing uploads
	s, _ = push(ctx, localDir, "", "")
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("second push: %v", err)
	}
	if server.uploadCount() != 2 {
		t.Errorf("second push uploaded again")
	}

	otherDir := filepath.Join(t.TempDir(), "other")
	s, _ = clone(ctx, remoteDir, otherDir, "", nil, false)
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("clone of the pushed commit: %v", err)
	}
	for name, content := range map[string]string{"assets/model.bin": v2, "assets/new.bin": added} {
		if got := readTestFile(t, filepath.Join(otherDir, name)); got != content {
			t.Errorf("other clone %s is %.60q, want its content", name, got)
		}
	}
	assertClean(t, otherDir)
}

func TestLFSRedactURL(t *testing.T) {
	if got := redactURL("https://user:token@git.example.com/o/r.git/info/lfs"); strings.Contains(got, "token") {
		t.Errorf("redactURL kept the password: %s", got)
	}
}

// Patterns match like git's: `git lfs track` writes a space as [[:space:]]
func TestLFSAttributePatterns(t *testing.T) {
	dir := t.TempDir()
	if _, err := git.PlainInit(dir, false); err != nil {
		t.Fatal(err)
	}
	attributes := strings.Join([]string{
		"public/logo-mark[[:space:]]copy.svg filter=lfs",
		`"public/quoted name.svg" filter=lfs`,
		"[!a]bc.bin filter=lfs",
		"v[[:digit:]].psd filter=lfs",
		"docs/** filter=lfs",
		"*.png filter=lfs",
		"keep.png -filter",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte(attributes), 0644); err != nil {
		t.Fatal(err)
	}
	repository, err := openRepository(nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	lfs := lfsOf(repository)
	if lfs == nil {
		t.Fatal("opened without the LFS filter")
	}

	// as `git check-attr filter` answers
	for name, want := range map[string]bool{
		"public/logo-mark copy.svg":  true,
		"public/logo-mark  copy.svg": false,
		"public/logo-markXcopy.svg":  false,
		"public/quoted name.svg":     true,
		"xbc.bin":                    true,
		"abc.bin":                    false,
		"v1.psd":                     true,
		"vx.psd":                     false,
		"docs/a/b.txt":               true,
		"sub/image.png":              true,
		"keep.png":                   false,
		"readme.md":                  false,
	} {
		if got := lfs.tracked(name); got != want {
			t.Errorf("tracked(%q) = %v, want %v", name, got, want)
		}
	}
}

// The index records the size and mtime of LFS files on disk, like git with
// git-lfs: native git sees them unchanged.
func TestLFSIndexMatchesGit(t *testing.T) {
	server := newFakeLFSServer(t)
	v1 := "model v1 " + strings.Repeat("x", 4096)
	server.add(v1)
	remoteDir, _, _, _ := lfsRemote(t, server, v1)

	localDir := filepath.Join(t.TempDir(), "clone")
	ctx, stream := mockStreamContext(t, localDir)
	s, _ := clone(ctx, remoteDir, localDir, "", nil, false)
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("clone: %v", err)
	}

	assertIndexSizes := func(when string) {
		t.Helper()
		repository, err := git.PlainOpen(localDir)
		if err != nil {
			t.Fatal(err)
		}
		idx, err := repository.Storer.Index()
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range idx.Entries {
			if !strings.HasSuffix(entry.Name, ".bin") {
				continue
			}
			info, err := os.Lstat(filepath.Join(localDir, entry.Name))
			if err != nil {
				t.Fatal(err)
			}
			if int64(entry.Size) != info.Size() || !entry.ModifiedAt.Equal(info.ModTime()) {
				t.Errorf("%s: index of %s records size %d, file has %d", when, entry.Name, entry.Size, info.Size())
			}
		}
	}
	assertNativeClean := func(when string) {
		t.Helper()
		if exec.Command("git", "lfs", "version").Run() != nil {
			return
		}
		if out, _ := exec.Command("git", "config", "--get", "filter.lfs.process").Output(); len(out) == 0 {
			return
		}
		out, err := exec.Command("git", "-C", localDir, "status", "--porcelain").CombinedOutput()
		if err != nil || len(out) != 0 {
			t.Errorf("%s: native git status: %s %v", when, out, err)
		}
	}

	assertIndexSizes("after clone")
	assertNativeClean("after clone")

	v2 := "model v2 " + strings.Repeat("y", 8192)
	if err := os.WriteFile(filepath.Join(localDir, "assets", "model.bin"), []byte(v2), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "assets", "new.bin"), []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := add(nil, localDir, "."); err != nil {
		t.Fatal(err)
	}
	assertIndexSizes("after add")
	if _, err := commit(nil, localDir, "v2", GitAuthor{Name: "Test", Email: "test@example.com"}); err != nil {
		t.Fatal(err)
	}
	assertIndexSizes("after commit")
	assertClean(t, localDir)
	assertNativeClean("after commit")
}
