package router

import (
	"bytes"
	"encoding/json"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fullstackedorg/fullstacked/internal/serialization"
	"fullstackedorg/fullstacked/internal/store"
)

func TestHandleRequest(t *testing.T) {
	root := t.TempDir()
	build := filepath.Join(root, "out")
	os.MkdirAll(build, 0o755)
	os.WriteFile(filepath.Join(build, "index.html"), []byte("<html>"), 0o644)
	os.WriteFile(filepath.Join(root, "style.css"), []byte("body{}"), 0o644)

	ctxId := store.NewContext(root, build, true)
	defer store.EndContext(ctxId)

	check := func(path string, body []byte, status int, mimeType string, data []byte) {
		t.Helper()
		s, m, d := HandleRequest(ctxId, path, body)
		if s != status || m != mimeType || (data != nil && !bytes.Equal(d, data)) {
			t.Fatalf("%s: %d %s %q", path, s, m, d)
		}
	}

	Platform = "test"
	check("/platform", nil, 200, "text/plain", []byte("test"))
	_, versionType, version := HandleRequest(ctxId, "/version", nil)
	if versionType != "application/json" || !bytes.HasPrefix(version, []byte("{")) {
		t.Fatalf("/version: %s %q", versionType, version)
	}
	check("/bridge", nil, 200, "text/plain", []byte("binary"))
	BinaryCalls = false
	check("/bridge", nil, 200, "text/plain", []byte("message"))
	BinaryCalls = true

	// the build directory first, then the root, directories serve index.html
	check("/", nil, 200, "text/html; charset=utf-8", []byte("<html>"))
	check("/style.css", nil, 200, "text/css; charset=utf-8", []byte("body{}"))
	check("/missing.js", nil, 404, "text/plain", []byte("Not Found"))

	s, m, d := HandleRequest(ctxId, "/call", echoPayload(t, ctxId, 3, []byte("hi")))
	if s != 200 || m != "application/octet-stream" || d[0] != types.CoreResponseData {
		t.Fatalf("/call: %d %s %v", s, m, d)
	}
	s, _, d = HandleRequest(ctxId, "/sync", []byte{ctxId})
	if s != 200 || d[0] != types.CoreResponseError {
		t.Fatalf("/sync with a bad payload: %d %v", s, d)
	}

	ctx, _ := store.GetContext(ctxId)
	ctx.Frames.Attach()
	check("/stream/detach", nil, 200, "text/plain", nil)
	if ctx.Frames.Attached() {
		t.Fatal("/stream/detach left the reader attached")
	}
}

func deepLinkPayload(ctxId uint8, url string) []byte {
	length, _ := serialization.NumberToUint4Bytes(len(url))
	payload := []byte{ctxId, 0, 0, 6, 0, types.STRING}
	payload = append(payload, length...)
	return append(payload, url...)
}

func deepLinkResult(t *testing.T, ctxId uint8, url string) float64 {
	t.Helper()
	response, err := CallWithResponse(ctxId, deepLinkPayload(ctxId, url))
	if err != nil || len(response) < 2 || response[0] != types.CoreResponseData {
		t.Fatalf("deeplink %s in %d: %v %v", url, ctxId, response, err)
	}
	result, _ := serialization.Deserialize(response, 1)
	return result.Data.(float64)
}

// an open link from the OS reaches the shell alone; in a project's context
// it answers 0, or -1 when no shell runs at all (the host then starts a main
// window for it); other links reach every context
func TestOpenLinkOpensItsOwnMainContext(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "demo"), 0o755)
	const link = "fullstacked:///open/demo?x=1"

	shell := store.NewHostContext(root, root, false)
	t.Cleanup(func() { store.EndContext(shell) })
	shellCtx, _ := store.GetContext(shell)
	project, _ := store.NewChildContext(shellCtx, filepath.Join(root, "demo"), false)
	t.Cleanup(func() { store.EndContext(project) })

	if got := deepLinkResult(t, project, link); got != -1 {
		t.Fatalf("a project's context: %v", got)
	}
	// the window just opened for the link (its deeplink plugin not
	// registered yet: queued), then no more
	if got := deepLinkResult(t, shell, link); got != 0 {
		t.Fatalf("a main context just started: %v", got)
	}
	if got := deepLinkResult(t, shell, link); got != -1 {
		t.Fatalf("a main context that took an open link already: %v", got)
	}
	if got := deepLinkResult(t, project, "fullstacked:///command/ls"); got != 0 {
		t.Fatalf("another link: %v", got)
	}
}

// a call runs in its caller's context: a page naming another context (the
// shell's, whose root is every project) in its payload is refused, through
// /call as through a message channel
func TestCallRunsInItsCallersContext(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "demo"), 0o755)
	shell := store.NewHostContext(root, root, false)
	t.Cleanup(func() { store.EndContext(shell) })
	shellCtx, _ := store.GetContext(shell)
	project, _ := store.NewChildContext(shellCtx, filepath.Join(root, "demo"), false)
	t.Cleanup(func() { store.EndContext(project) })

	forged := deepLinkPayload(shell, "fullstacked:///command/ls")
	if _, err := CallWithResponse(project, forged); err == nil {
		t.Fatal("a project's call ran in the shell's context")
	}
	if response, framed := CallForMessage(project, forged); framed || response[0] != types.CoreResponseError {
		t.Fatalf("message call: %v", response)
	}
	status, _, response := HandleRequest(project, "/call", forged)
	if status != 200 || response[0] != types.CoreResponseError {
		t.Fatalf("POST /call: %d %v", status, response)
	}
	if _, err := Call(project, forged); err == nil {
		t.Fatal("call ran in the shell's context")
	}
	// its own context still works
	if got := deepLinkResult(t, project, "fullstacked:///command/ls"); got != 0 {
		t.Fatalf("own call: %v", got)
	}
}

func directDeepLink(t *testing.T, caller uint8, target uint8, url string) ([]byte, error) {
	t.Helper()
	payload := []byte{caller, 0, 0, 6, 0}
	for _, d := range []types.SerializableData{url, true, float64(target)} {
		serialized, err := serialization.Serialize(d)
		if err != nil {
			t.Fatal(err)
		}
		payload = append(payload, serialized...)
	}
	return CallWithResponse(caller, payload)
}

// a direct deeplink (plugin.deeplink(url, ctx)) reaches a context in the
// caller's root or under it, never another project
func TestDirectDeepLinkStaysUnderTheCallersRoot(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "demo"), 0o755)
	os.MkdirAll(filepath.Join(root, "other"), 0o755)
	shell := store.NewHostContext(root, root, false)
	t.Cleanup(func() { store.EndContext(shell) })
	shellCtx, _ := store.GetContext(shell)
	demo, _ := store.NewChildContext(shellCtx, filepath.Join(root, "demo"), false)
	t.Cleanup(func() { store.EndContext(demo) })
	other, _ := store.NewChildContext(shellCtx, filepath.Join(root, "other"), false)
	t.Cleanup(func() { store.EndContext(other) })

	const link = "fullstacked:///open/demo?x=1"
	response, err := directDeepLink(t, shell, demo, link)
	if err != nil || response[0] != types.CoreResponseData {
		t.Fatalf("the shell to a project under its root: %v %v", response, err)
	}
	response, err = directDeepLink(t, other, demo, link)
	if err != nil || response[0] != types.CoreResponseError ||
		!bytes.Contains(response, []byte("outside the context's root")) {
		t.Fatalf("a project to another project: %v %v", response, err)
	}
	response, err = directDeepLink(t, demo, shell, link)
	if err != nil || response[0] != types.CoreResponseError {
		t.Fatalf("a project to the shell: %v %v", response, err)
	}
}

// a call of the core module (mod 0) from ctxId, with its arguments
func coreCall(t *testing.T, ctxId uint8, fn uint8, data ...types.SerializableData) types.DeserializedData {
	t.Helper()
	payload := []byte{ctxId, 0, 0, fn, 0}
	for _, d := range data {
		serialized, err := serialization.Serialize(d)
		if err != nil {
			t.Fatal(err)
		}
		payload = append(payload, serialized...)
	}
	response, err := CallWithResponse(ctxId, payload)
	if err != nil || len(response) < 2 || response[0] != types.CoreResponseData {
		t.Fatalf("call %d in %d: %v %v", fn, ctxId, response, err)
	}
	result, err := serialization.Deserialize(response, 1)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// the env a context is run with is the one its page reads (process.env),
// SAFE added in safe mode; the new context reads it as itself
func TestRunPassesItsEnvToTheNewContext(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "demo"), 0o755)
	shell := store.NewHostContext(root, root, false)
	t.Cleanup(func() { store.EndContext(shell) })

	env := map[string]string{"DIR_VAR": "dir_val", "OVERRIDE_VAR": "from_cli"}
	var id uint8
	ran := coreCall(t, shell, uint8(Run), "/demo", env, true).Data.(types.DeserializedRawObject).Data
	if err := json.Unmarshal(ran, &id); err != nil || id == shell {
		t.Fatalf("run: %s %v", ran, err)
	}
	t.Cleanup(func() { store.EndContext(id) })

	got := map[string]string{}
	raw := coreCall(t, id, uint8(GetEnv)).Data.(types.DeserializedRawObject).Data
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"DIR_VAR": "dir_val", "OVERRIDE_VAR": "from_cli", store.SafeEnv: "1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env of the new context: %v, want %v", got, want)
	}
}

// a host says which window got the focus; a window still loading that takes
// an open link keeps it, so the same pin tapped again comes back to it
func TestFocusedAndTheLinkAWindowTook(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "demo"), 0o755)
	first := store.NewHostContext(root, root, false)
	t.Cleanup(func() { store.EndContext(first) })
	second := store.NewHostContext(root, root, false)
	t.Cleanup(func() { store.EndContext(second) })

	for _, id := range []uint8{second, first} {
		if response, err := CallWithResponse(id, []byte{id, 0, 0, uint8(Focused), 0}); err != nil || response[0] != types.CoreResponseData {
			t.Fatalf("focused %d: %v %v", id, response, err)
		}
	}
	firstCtx, _ := store.GetContext(first)
	secondCtx, _ := store.GetContext(second)
	if firstCtx.FocusedAt <= secondCtx.FocusedAt {
		t.Fatalf("focused last: %d, before: %d", firstCtx.FocusedAt, secondCtx.FocusedAt)
	}

	const link = "fullstacked:///run/demo?dock=3"
	if got := deepLinkResult(t, first, link); got != 0 {
		t.Fatalf("the loading window takes it: %v", got)
	}
	if firstCtx.ProvisionalLink != link {
		t.Fatalf("provisional link: %q", firstCtx.ProvisionalLink)
	}
}
