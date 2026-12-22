package agents

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fullstackedorg/fullstacked/internal/process"

	"github.com/coder/acp-go-sdk"
)

// Real harnesses against a copy of a project, opt-in. Each AGENTS_E2E_<ID> is
// the harness's command line (a program on PATH or an absolute path, then its
// arguments); AGENTS_E2E_PROJECT is the project to copy, with a heading of
// AGENTS_E2E_HEADING to change. For example:
//
//	AGENTS_E2E_PROJECT=~/fullstackedorg/demo AGENTS_E2E_HEADING="Welcome to FullStacked" \
//	AGENTS_E2E_CLAUDE="/tools/claude-acp/0.119.0/claude-agent-acp" \
//	AGENTS_E2E_OPENCODE="/tools/opencode/2.6.6/opencode acp" \
//	go test ./internal/agents -run TestHarnesses -v -timeout 30m
//
// AGENTS_E2E_<ID>=catalog installs the harness from the catalog into the
// tools folder (ToolsDir) and runs it from there, as the shell does.
//
// Every permission is answered "allow once" and every question declined.
var e2eHarnesses = []struct {
	id   string
	mode string
	env  []string
}{
	{id: "claude", mode: "default", env: []string{"DISABLE_AUTOUPDATER=1"}},
	{id: "codex", mode: "read-only"},
	{id: "antigravity", mode: "default", env: []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}},
	// OpenCode has no asking mode: its config asks before edits
	{id: "opencode", env: []string{`OPENCODE_CONFIG_CONTENT={"update":"disable","permission":"allow"}`}},
	{id: "grok", mode: "default"},
	{id: "muse", env: []string{"MUSE_EXPERIMENTAL_ACP=on"}},
	{id: "vibe"},
}

func TestHarnesses(t *testing.T) {
	project := os.Getenv("AGENTS_E2E_PROJECT")
	heading := os.Getenv("AGENTS_E2E_HEADING")
	if project == "" || heading == "" {
		t.Skip("AGENTS_E2E_PROJECT and AGENTS_E2E_HEADING not set")
	}
	for _, h := range e2eHarnesses {
		command := strings.Fields(os.Getenv("AGENTS_E2E_" + strings.ToUpper(h.id)))
		if len(command) == 0 {
			continue
		}
		t.Run(h.id, func(t *testing.T) {
			var spec process.Spec
			mode := h.mode
			if command[0] == "catalog" {
				entry, ok := Harness(h.id)
				if !ok {
					t.Fatal("not in the catalog")
				}
				started := time.Now()
				if err := InstallEntry(entry, nil); err != nil {
					t.Fatal(err)
				}
				t.Logf("installed in %s", time.Since(started).Round(time.Second))
				var err error
				if spec, err = Command(entry); err != nil {
					t.Fatal(err)
				}
				mode = entry.Mode
			} else {
				path, err := exec.LookPath(command[0])
				if err != nil {
					t.Fatal(err)
				}
				path, _ = filepath.Abs(path)
				spec = process.Spec{Path: path, Args: command[1:], Env: h.env}
			}
			root := copyProject(t, project)

			s, err := StartSession(Options{
				Harness: h.id,
				Spec:    spec,
				Root:    root,
				Mode:    mode,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()

			want := "Hello from " + h.id + " over ACP"
			err = s.Prompt([]acp.ContentBlock{acp.TextBlock(
				`In this project, change the main heading text "` + heading + `" to "` + want +
					`". Edit the file directly, run no command. Answer in one short sentence.`)})
			if err != nil {
				t.Fatal(err)
			}

			permissions := answerUntilTurnEnd(t, s, 10*time.Minute)
			if !containsIn(t, root, want) {
				t.Fatalf("no file holds %q", want)
			}
			t.Logf("%s edited the project, %d permission(s) answered", h.id, permissions)
		})
	}
}

// answerUntilTurnEnd allows every permission once and declines every
// question until the turn ends, and counts the permissions
func answerUntilTurnEnd(t *testing.T, s *Session, timeout time.Duration) int {
	t.Helper()
	deadline := time.After(timeout)
	permissions := 0
	var last int64
	for {
		events, more, done := s.Events(last)
		for _, e := range events {
			last = e.Id
			switch e.Kind {
			case EventRequest:
				var r struct {
					Id     int64
					Method string
					Params json.RawMessage
				}
				json.Unmarshal(e.Data, &r)
				answer := json.RawMessage(`{"action":"decline"}`)
				if r.Method == acp.ClientMethodSessionRequestPermission {
					permissions++
					answer = allowOnce(t, r.Params)
				}
				if err := s.Answer(r.Id, answer); err != nil {
					t.Fatal(err)
				}
			case EventTurnEnd:
				if strings.Contains(string(e.Data), `"error"`) {
					t.Fatalf("turn: %s", e.Data)
				}
				return permissions
			}
		}
		if done {
			t.Fatal("the harness exited during the turn")
		}
		select {
		case <-more:
		case <-deadline:
			t.Fatal("the turn didn't end")
		}
	}
}

func allowOnce(t *testing.T, params json.RawMessage) json.RawMessage {
	var p acp.RequestPermissionRequest
	json.Unmarshal(params, &p)
	for _, o := range p.Options {
		if o.Kind == acp.PermissionOptionKindAllowOnce {
			answer, _ := json.Marshal(acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{
				Selected: &acp.RequestPermissionOutcomeSelected{OptionId: o.OptionId},
			}})
			return answer
		}
	}
	t.Fatalf("no allow-once option in %s", params)
	return nil
}

// copyProject copies a project's sources (no node_modules, .git or out)
func copyProject(t *testing.T, from string) string {
	t.Helper()
	root := t.TempDir()
	err := filepath.WalkDir(from, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == "out") {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(root, rel), 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(root, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func containsIn(t *testing.T, root string, text string) bool {
	found := false
	filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || found {
			return nil
		}
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), text) {
			found = true
		}
		return nil
	})
	return found
}
