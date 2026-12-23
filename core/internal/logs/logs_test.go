package logs

import (
	"encoding/json"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newContext(t *testing.T) *types.Context {
	t.Helper()
	root := t.TempDir()
	id := store.NewHostContext(root, filepath.Join(root, "out"), false)
	ctx, _ := store.GetContext(id)
	t.Cleanup(func() {
		store.CloseContext(types.ContextRef{Id: ctx.Id, Serial: ctx.Serial}, false)
	})
	return ctx
}

func write(t *testing.T, ctx *types.Context, entries ...written) {
	t.Helper()
	batch, _ := json.Marshal(entries)
	if err := Write(ctx, batch); err != nil {
		t.Fatal(err)
	}
}

func console(level string, text string) written {
	return written{Time: 1, Level: level, Kind: "console", Text: text}
}

func texts(entries []types.LogEntry) string {
	all := []string{}
	for _, entry := range entries {
		all = append(all, entry.Text)
	}
	return strings.Join(all, " ")
}

func TestKeptOnlyWhenAskedFor(t *testing.T) {
	ctx := newContext(t)
	if err := Write(ctx, []byte("[]")); err == nil {
		t.Fatal("a page wrote logs nobody asked for")
	}
	logs := store.KeepLogs(ctx, nil)
	write(t, ctx, console("log", "a"), console("warn", "b"), console("error", "c"), console("other", "d"),
		written{Level: "log", Kind: "invented", Text: "e"})

	for _, one := range []struct {
		after uint64
		level string
		want  string
	}{{0, "", "a b c"}, {1, "", "b c"}, {0, "info", "a b c"}, {0, "warn", "b c"}, {2, "error", "c"}} {
		filter, err := NewFilter(one.after, one.level)
		if err != nil {
			t.Fatal(err)
		}
		if got := texts(Read(logs, filter)); got != one.want {
			t.Errorf("after %d, %q: %q, not %q", one.after, one.level, got, one.want)
		}
	}
	if _, err := NewFilter(0, "loud"); err == nil {
		t.Error("an unknown level was taken")
	}
}

func TestOldEntriesLeave(t *testing.T) {
	ctx := newContext(t)
	logs := store.KeepLogs(ctx, nil)
	for i := 0; i < 3; i++ {
		batch := []written{}
		for j := 0; j < 500; j++ {
			batch = append(batch, console("log", "x"))
		}
		write(t, ctx, batch...)
	}
	kept := Read(logs, Filter{})
	if len(kept) != maxEntries || kept[0].Id != 501 || kept[len(kept)-1].Id != 1500 {
		t.Fatalf("%d kept, from %d", len(kept), kept[0].Id)
	}

	write(t, ctx, console("log", strings.Repeat("é", maxText)))
	last := Read(logs, Filter{after: 1500})[0].Text
	if len(last) > maxText+4 || !strings.HasSuffix(last, "é…") {
		t.Errorf("a long text isn't cut: %d bytes", len(last))
	}
	for i := 0; i < 100; i++ {
		write(t, ctx, console("log", strings.Repeat("y", maxText)))
	}
	if logs.Size > maxSize {
		t.Errorf("%d bytes kept", logs.Size)
	}
}

func TestSecretsAreHidden(t *testing.T) {
	hide := hider(map[string]string{
		"AUTH_TOKEN":   "abcdef0123456789",
		"LONG_KEY":     "abcdef0123456789-and-more",
		"DATABASE_URL": "postgres://me:hunter22@db:5432/app",
		"AUTH_URL":     "https://auth.example.com",
		"NODE_ENV":     "development",
		"PIN_KEY":      "1234",
	})
	for text, want := range map[string]string{
		"sent abcdef0123456789":                        "sent [AUTH_TOKEN]",
		"sent abcdef0123456789-and-more":               "sent [LONG_KEY]",
		"to postgres://me:hunter22@db:5432/app":        "to [DATABASE_URL]",
		"to redis://:other-one@cache":                  "to redis://:[hidden]@cache",
		"Authorization: Bearer eyJhbGciOi.x":           "Authorization: Bearer [hidden]",
		"https://auth.example.com 1234 in development": "https://auth.example.com 1234 in development",
	} {
		if got := hide(text); got != want {
			t.Errorf("%q is %q, not %q", text, got, want)
		}
	}
}

func TestLogsFile(t *testing.T) {
	ctx := newContext(t)
	if _, err := OpenFile(ctx, "/../outside.jsonl"); err == nil {
		t.Error("a file outside of the root was taken")
	}
	outside := t.TempDir()
	links := os.Symlink(outside, filepath.Join(ctx.Directories.Root, "link")) == nil
	if links {
		// the CLI itself may follow it, a project may not
		ctx.Host = false
		if _, err := OpenFile(ctx, "/link/logs.jsonl"); err == nil {
			t.Error("a link leading outside was followed")
		}
	}

	file, err := OpenFile(ctx, "/logs.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(ctx.Directories.Root, "logs.jsonl")
	store.KeepLogs(ctx, file)
	write(t, ctx, console("log", "one <b>"), console("error", "two\nlines"))
	contents, _ := os.ReadFile(name)
	lines := strings.Split(strings.TrimSpace(string(contents)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"one <b>"`) {
		t.Fatalf("%q", contents)
	}

	file.Write([]byte(strings.Repeat(strings.Repeat("z", 1023)+"\n", maxFile/1024+1)))
	write(t, ctx, console("log", "three"))
	contents, _ = os.ReadFile(name)
	if len(contents) > maxFile/2+200 || contents[1023] != '\n' || !strings.Contains(string(contents), `"three"`) {
		t.Errorf("a large file keeps its newer half: %d bytes", len(contents))
	}

	// opened twice, each adds to its end
	again, err := OpenFile(ctx, "/logs.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	writeFile(again, []types.LogEntry{{Text: "from another"}})
	write(t, ctx, console("log", "and back"))
	contents, _ = os.ReadFile(name)
	for _, text := range []string{`"three"`, `"from another"`, `"and back"`} {
		if !strings.Contains(string(contents), text) {
			t.Errorf("%s was written over", text)
		}
	}

	// a project that puts a link in its place gets nothing written there
	if links && os.Remove(name) == nil {
		target := filepath.Join(outside, "target")
		os.WriteFile(target, nil, 0600)
		os.Symlink(target, name)
		write(t, ctx, console("log", "four"))
		if contents, _ := os.ReadFile(target); len(contents) != 0 {
			t.Errorf("written outside: %q", contents)
		}
	}
}

func TestSourcesOfABundle(t *testing.T) {
	ctx := newContext(t)
	root := ctx.Directories.Root
	files := map[string]string{
		"src/app.ts": "const a = 'one';\nfail(a);\nsame();\nsame();\n",
		"out/index.js": "// lib:/lib/fs/index.ts\nread();\n// ../elsewhere/src/app.ts\n" +
			"var a = \"one\";\n  fail(a);\nsame();\n",
	}
	for name, contents := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0755)
		os.WriteFile(filepath.Join(root, name), []byte(contents), 0644)
	}
	logs := store.KeepLogs(ctx, nil)
	place := func(line string) string { return "at x (http://localhost:9000/index.js:" + line + ")" }
	write(t, ctx,
		written{Level: "error", Kind: "error", Text: "Error: no\n" + place("2:1") + "\n" + place("5:3"),
			At: place("2:1") + "\n" + place("5:3")},
		written{Level: "log", Kind: "console", Text: "b", At: "log@fs://localhost/@fullstacked/logs.js:1:1\nfs://localhost/index.js:6:1"},
		written{Level: "log", Kind: "console", Text: "c", At: "http://localhost/../../etc/passwd:1:1"},
	)
	entries := Read(logs, Filter{})
	if entries[0].Source != "src/app.ts:2" || entries[0].Code != "fail(a);" {
		t.Errorf("%+v", entries[0])
	}
	if entries[0].Text != "Error: no\nat x (fullstacked:fs/index.ts)\nat x (src/app.ts:2)" {
		t.Errorf("%q", entries[0].Text)
	}
	if entries[1].Source != "src/app.ts" {
		t.Errorf("a line that isn't the only one: %+v", entries[1])
	}
	if entries[2].Source != "" {
		t.Errorf("%+v", entries[2])
	}
}
