package typescript

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	v := CompilerVersion()
	if v == "" || strings.Contains(v, "-") {
		t.Fatalf("version %q: want a stable release", v)
	}
}

func TestTscReportsAndClearsATypeError(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tsconfig.json", `{"compilerOptions":{"strict":true,"noEmit":true,"lib":["ES2022"]}}`)
	write("index.ts", "const n: number = \"one\";\nexport { n };\n")

	out := &bytes.Buffer{}
	if status := Run(context.Background(), dir, nil, out); status == 0 {
		t.Fatalf("status 0 with a type error, output:\n%s", out)
	}
	if !strings.Contains(out.String(), "TS2322") || !strings.Contains(out.String(), "index.ts") {
		t.Fatalf("want error TS2322 in index.ts, got:\n%s", out)
	}

	write("index.ts", "const n: number = 1;\nexport { n };\n")
	out.Reset()
	if status := Run(context.Background(), dir, nil, out); status != 0 {
		t.Fatalf("status %d once fixed, output:\n%s", status, out)
	}
}

func TestTscVersionFlag(t *testing.T) {
	out := &bytes.Buffer{}
	if status := Run(context.Background(), t.TempDir(), []string{"--version"}, out); status != 0 {
		t.Fatalf("status %d", status)
	}
	if !strings.Contains(out.String(), CompilerVersion()) {
		t.Fatalf("--version printed %q, want %s", out, CompilerVersion())
	}
}
