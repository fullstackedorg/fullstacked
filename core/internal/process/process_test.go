//go:build (unix && !ios && !android) || windows

package process

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary is also the program the tests start: with PROCESS_HELPER
// set, it runs that mode instead of the tests.
func TestMain(m *testing.M) {
	if mode := os.Getenv("PROCESS_HELPER"); mode != "" {
		helper(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func helper(mode string) {
	switch mode {
	case "echo":
		// stdin back on stdout, line by line, until stdin closes
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			fmt.Println(scanner.Text())
		}
	case "exit":
		code, _ := strconv.Atoi(os.Getenv("EXIT_CODE"))
		fmt.Fprintln(os.Stderr, "exiting")
		os.Exit(code)
	case "where":
		wd, _ := os.Getwd()
		fmt.Println(wd)
		fmt.Println(os.Getenv("HARNESS_VAR"))
	case "tree":
		// a child with a process group of its own (detached, setsid): it
		// outlives this program unless its tree is killed
		child, err := Start(Spec{
			Path: os.Args[0],
			Env:  []string{"PROCESS_HELPER=sleep"},
			Dir:  filepath.Dir(os.Args[0]),
		})
		if err != nil {
			fmt.Println("error", err)
			return
		}
		fmt.Println(child.Pid())
		time.Sleep(time.Hour)
	case "tree-plain":
		// a child in this program's group, as most programs start them
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "PROCESS_HELPER=sleep")
		if err := child.Start(); err != nil {
			fmt.Println("error", err)
			return
		}
		fmt.Println(child.Process.Pid)
		time.Sleep(time.Hour)
	case "sleep":
		time.Sleep(time.Hour)
	case "stubborn":
		// ignores SIGTERM and stdin closing: only the forced kill ends it
		ignoreTerm()
		fmt.Println("ready")
		time.Sleep(time.Hour)
	}
}

func start(t *testing.T, mode string, env ...string) *Process {
	t.Helper()
	p, err := Start(Spec{
		Path: os.Args[0],
		Env:  append([]string{"PROCESS_HELPER=" + mode}, env...),
		Dir:  t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Kill(time.Second) })
	return p
}

func TestStdio(t *testing.T) {
	p := start(t, "echo")
	lines := bufio.NewReader(p.Stdout)

	for _, want := range []string{"hello", "world"} {
		fmt.Fprintln(p.Stdin, want)
		got, err := lines.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(got) != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}

	p.Stdin.Close()
	if code := p.ExitCode(); code != 0 {
		t.Fatalf("exit code %d", code)
	}
}

func TestExitCodeAndStderr(t *testing.T) {
	p := start(t, "exit", "EXIT_CODE=3")
	stderr, _ := io.ReadAll(p.Stderr)
	if code := p.ExitCode(); code != 3 {
		t.Fatalf("exit code %d, want 3", code)
	}
	if strings.TrimSpace(string(stderr)) != "exiting" {
		t.Fatalf("stderr %q", stderr)
	}
}

func TestDirAndEnv(t *testing.T) {
	dir := t.TempDir()
	p, err := Start(Spec{
		Path: os.Args[0],
		Env:  []string{"PROCESS_HELPER=where", "HARNESS_VAR=from-spec"},
		Dir:  dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(p.Stdout)
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		t.Fatalf("output %q", out)
	}
	if !samePath(t, strings.TrimSpace(lines[0]), dir) {
		t.Fatalf("working directory %q, want %q", lines[0], dir)
	}
	if strings.TrimSpace(lines[1]) != "from-spec" {
		t.Fatalf("HARNESS_VAR %q", lines[1])
	}
}

func TestKillReachesTheTree(t *testing.T) {
	for _, mode := range []string{"tree-plain", "tree"} {
		t.Run(mode, func(t *testing.T) { killTree(t, mode) })
	}
}

func killTree(t *testing.T, mode string) {
	p := start(t, mode)
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("child pid: %q", line)
	}
	if !alive(child) {
		t.Fatal("the child isn't running")
	}

	p.Kill(time.Second)

	waitGone(t, child)
}

func TestKillForcesAfterGrace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGTERM on Windows: the job is always terminated")
	}
	p := start(t, "stubborn")
	bufio.NewReader(p.Stdout).ReadString('\n')

	began := time.Now()
	p.Kill(300 * time.Millisecond)
	if elapsed := time.Since(began); elapsed < 300*time.Millisecond {
		t.Fatalf("killed after %v, before the grace period", elapsed)
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("still running after Kill")
	}
}

func TestEndContextKillsWhatItOwns(t *testing.T) {
	owner := start(t, "sleep")
	other := start(t, "sleep")
	Own(250, owner)
	Own(251, other)

	EndContext(250)

	select {
	case <-owner.Done():
	default:
		t.Fatal("the owned process still runs")
	}
	select {
	case <-other.Done():
		t.Fatal("another context's process was killed")
	case <-time.After(100 * time.Millisecond):
	}
	EndContext(251)
}

func TestAvailableOnDesktops(t *testing.T) {
	if err := Available(); err != nil {
		t.Fatalf("unavailable on a desktop host: %v", err)
	}
}

func TestSandboxedMacAppIsUnavailable(t *testing.T) {
	t.Setenv("APP_SANDBOX_CONTAINER_ID", "org.fullstacked.test")
	if err := Available(); err != ErrUnavailable {
		t.Fatalf("sandboxed: %v, want unavailable", err)
	}
	if _, err := Start(Spec{Path: os.Args[0], Dir: t.TempDir()}); err != ErrUnavailable {
		t.Fatalf("sandboxed start: %v, want unavailable", err)
	}
}

func TestRefusesRelativePathsAndNoDirectory(t *testing.T) {
	if _, err := Start(Spec{Path: "sleep", Dir: t.TempDir()}); err == nil {
		t.Fatal("a relative path started")
	}
	if _, err := Start(Spec{Path: os.Args[0]}); err == nil {
		t.Fatal("started without a working directory")
	}
}

func TestMergeEnv(t *testing.T) {
	got := mergeEnv([]string{"A=1", "B=2"}, []string{"B=3", "C=4"})
	want := []string{"A=1", "B=3", "C=4"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d still runs", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func samePath(t *testing.T, a, b string) bool {
	t.Helper()
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return strings.EqualFold(ra, rb)
}
