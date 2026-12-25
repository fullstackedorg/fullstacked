package git

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"fullstackedorg/fullstacked/internal/gittest"
)

// A file ignored on this computer only (.git/info/exclude) isn't in the
// status, and `add .` doesn't stage it: it may hold secrets.
func TestInfoExclude(t *testing.T) {
	dir := t.TempDir()
	gittest.Run(t, dir, "init", "-b", "main", dir)
	ctx, _ := mockStreamContext(t, dir)

	for name, content := range map[string]string{
		".git/info/exclude": "# this computer's\n\n/.env\n*.local\n",
		".gitignore":        "out\n",
		".env":              "TOKEN=secret",
		"sub/.env":          "FOLLOWED=1",
		"sub/a.local":       "",
		"out/index.js":      "",
		"index.ts":          "",
	} {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	expected := []string{".gitignore", "index.ts", "sub/.env"}

	before, err := status(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(before.Untracked)
	if !reflect.DeepEqual(before.Untracked, expected) {
		t.Fatalf("untracked: %v", before.Untracked)
	}

	if err := add(ctx, dir, "."); err != nil {
		t.Fatal(err)
	}
	after, err := status(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	staged := []string{}
	for _, files := range after.Staged {
		staged = append(staged, files...)
	}
	sort.Strings(staged)
	if !reflect.DeepEqual(staged, expected) {
		t.Fatalf("staged: %v", staged)
	}
}
