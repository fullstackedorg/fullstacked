package agents

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// attach sends data in parts of size part, and gives the file's id
func (c *testClient) attach(thread, name string, data []byte, part int) string {
	c.t.Helper()
	var file Attached
	c.call("attach", map[string]any{"thread": thread, "name": name, "size": len(data)}, &file)
	for file.Written < int64(len(data)) {
		end := min(int(file.Written)+part, len(data))
		c.call("write", map[string]any{
			"thread": thread, "file": file.Id, "offset": file.Written, "data": data[file.Written:end],
		}, &file)
	}
	return file.Id
}

func attachedPath(t *testing.T, thread, file, name string) string {
	t.Helper()
	dir, err := filesDir(thread)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, file, name)
}

func TestFilesOfAPrompt(t *testing.T) {
	useConfigDir(t)
	root := t.TempDir()
	c := connect(t, serveFake(t, root, nil), "/")

	var agent AgentInfo
	c.call("agent", nil, &agent)
	if agent.MaxFile != MaxFile {
		t.Fatalf("the agent takes files of %d bytes", agent.MaxFile)
	}
	var thread ThreadInfo
	c.call("start", map[string]any{"harness": "claude"}, &thread)
	c.call("follow", map[string]any{"thread": thread.Id}, nil)

	data := bytes.Repeat([]byte{0, 1, 2, 0xff}, 1000)
	image := c.attach(thread.Id, "holiday photo.png", data, 1024)
	empty := c.attach(thread.Id, "empty.txt", nil, 1)
	path := attachedPath(t, thread.Id, image, "holiday photo.png")
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the file has %d bytes: %v", len(got), err)
	}

	c.call("prompt", map[string]any{"thread": thread.Id, "text": "files", "files": []string{image, empty}}, nil)

	// readers see links and the text, not what the harness was told
	event := c.until(ofKind(EventPrompt))
	var sent struct {
		Prompt []struct{ Type, Name, Uri, Text string }
	}
	json.Unmarshal(event.Event.Data, &sent)
	if len(sent.Prompt) != 3 || sent.Prompt[0].Type != "resource_link" || sent.Prompt[0].Name != "holiday photo.png" ||
		!strings.HasPrefix(sent.Prompt[0].Uri, "file:///") || sent.Prompt[2].Text != "files" {
		t.Fatalf("the prompt is %s", event.Event.Data)
	}
	told := c.until(saying("- "))
	var update struct {
		Update struct{ Content struct{ Text string } }
	}
	json.Unmarshal(told.Event.Data, &update)
	if !strings.Contains(update.Update.Content.Text, "- "+path+" (4000 bytes)") {
		t.Fatalf("the harness was told %s", update.Update.Content.Text)
	}
	c.until(ofKind(EventTurnEnd))

	// it can read them through the client too, but nothing else out of the project
	c.call("prompt", map[string]any{"thread": thread.Id, "text": "read " + attachedPath(t, thread.Id, empty, "empty.txt")}, nil)
	c.until(saying("content "))
	c.until(ofKind(EventTurnEnd))
	threads := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(path)))), "settings.json")
	c.call("prompt", map[string]any{"thread": thread.Id, "text": "read " + threads}, nil)
	c.until(saying("outside of the project"))
	c.until(ofKind(EventTurnEnd))

	// files alone are a prompt; sent once
	photo := c.attach(thread.Id, "b.jpg", []byte("jpg"), 3)
	c.call("prompt", map[string]any{"thread": thread.Id, "files": []string{photo}}, nil)
	c.until(ofKind(EventTurnEnd))
	if err := c.try("prompt", map[string]any{"thread": thread.Id, "text": "hello", "files": []string{photo}}, nil); err == nil {
		t.Fatal("sent the same file twice")
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatal("the project's folder isn't empty")
	}
}

func TestAttachRefuses(t *testing.T) {
	useConfigDir(t)
	c := connect(t, serveFake(t, t.TempDir(), nil), "/")
	var thread, other ThreadInfo
	c.call("start", map[string]any{"harness": "claude"}, &thread)
	c.call("start", map[string]any{"harness": "claude"}, &other)

	refused := func(why, method string, params map[string]any) {
		t.Helper()
		if err := c.try(method, params, nil); err == nil || !strings.Contains(err.Error(), why) {
			t.Fatalf("%s answered %v, not %q", method, err, why)
		}
	}
	refused("too large", "attach", map[string]any{"thread": thread.Id, "name": "film.mov", "size": MaxFile + 1})
	refused("too large", "attach", map[string]any{"thread": thread.Id, "name": "film.mov", "size": -1})
	refused("no thread", "attach", map[string]any{"thread": "../..", "name": "a", "size": 1})

	var file Attached
	c.call("attach", map[string]any{"thread": thread.Id, "name": "a.txt", "size": 4}, &file)
	refused("larger", "write", map[string]any{"thread": thread.Id, "file": file.Id, "data": []byte("12345")})
	refused("received whole", "prompt", map[string]any{"thread": thread.Id, "text": "hello", "files": []string{file.Id}})
	refused("attach it again", "write", map[string]any{"thread": other.Id, "file": file.Id, "data": []byte("1")})
	refused("attach it again", "prompt", map[string]any{"thread": thread.Id, "text": "hello", "files": []string{"../" + file.Id}})

	// a part sent twice, its answer lost
	for range 2 {
		c.call("write", map[string]any{"thread": thread.Id, "file": file.Id, "data": []byte("12")}, &file)
		if file.Written != 2 {
			t.Fatalf("%d bytes written", file.Written)
		}
	}
	c.call("write", map[string]any{"thread": thread.Id, "file": file.Id, "offset": 2, "data": []byte("34")}, &file)
	path := attachedPath(t, thread.Id, file.Id, "a.txt")
	if got, _ := os.ReadFile(path); string(got) != "1234" {
		t.Fatalf("the file is %q", got)
	}

	c.call("detach", map[string]any{"thread": thread.Id, "file": file.Id}, nil)
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("a file taken off is still there")
	}
}

func TestOnlyFilesSentAreKept(t *testing.T) {
	useConfigDir(t)
	folder := t.TempDir()
	first := serveFake(t, folder, nil)
	c := connect(t, first, "/")
	var thread ThreadInfo
	c.call("start", map[string]any{"harness": "claude"}, &thread)
	c.call("follow", map[string]any{"thread": thread.Id}, nil)
	sent := c.attach(thread.Id, "sent.txt", []byte("1"), 1)
	unsent := c.attach(thread.Id, "unsent.txt", []byte("1"), 1)
	c.call("prompt", map[string]any{"thread": thread.Id, "text": "hello", "files": []string{sent}}, nil)
	c.until(ofKind(EventTurnEnd))
	first.Close()

	serveFake(t, folder, nil)
	if _, err := os.Stat(attachedPath(t, thread.Id, sent, "sent.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(attachedPath(t, thread.Id, unsent, "unsent.txt")); !os.IsNotExist(err) {
		t.Fatal("a file never sent is still there")
	}
}

func TestFilesAreReplayedAsLinks(t *testing.T) {
	files := []Attached{
		{Name: "a (1 bytes).png", Size: 12, path: "/config/files/t/1/a (1 bytes).png"},
		{Name: "b.pdf", Size: 3, path: "/config/files/t/2/b.pdf"},
	}
	for _, text := range []string{
		Briefing + filesText(files) + "what are these?",
		filesText(files) + "\nwhat are these?",
	} {
		raw, _ := json.Marshal(map[string]any{"sessionId": "1", "update": map[string]any{
			"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": text},
		}})
		shown := shownUpdate(raw)
		if len(shown) != 3 {
			t.Fatalf("%d updates", len(shown))
		}
		for i, expected := range []string{`"name":"a (1 bytes).png"`, `"name":"b.pdf"`, `"text":"what are these?"`} {
			if !strings.Contains(string(shown[i]), expected) || strings.Contains(string(shown[i]), "End of") {
				t.Fatalf("update %d is %s", i, shown[i])
			}
		}
	}
}

func TestCleanName(t *testing.T) {
	for name, expected := range map[string]string{
		"photo.png":               "photo.png",
		"Été 2026 – été.xlsx":     "Été 2026 – été.xlsx",
		"../../etc/passwd":        "passwd",
		`C:\Users\me\report.docx`: "report.docx",
		"a\nb\t.txt":              "a_b_.txt",
		`what?"<now>.txt`:         "what___now_.txt",
		"":                        "file_",
		"..":                      "file_",
		unsentMark:                "file_unsent",
		"CON.txt":                 "file_CON.txt",
		"console.txt":             "console.txt",
		"trailing. . ":            "trailing",
	} {
		if got := cleanName(name); got != expected {
			t.Errorf("%q is %q, not %q", name, got, expected)
		}
	}
	long := cleanName(strings.Repeat("é", 300) + ".pdf")
	if len(long) > maxName || !strings.HasSuffix(long, "é.pdf") {
		t.Errorf("%q, %d bytes", long, len(long))
	}
}
