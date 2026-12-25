package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fullstackedorg/fullstacked/internal/process"

	"github.com/coder/acp-go-sdk"
)

// A harness's way to sign in (initialize's authMethods), subscriptions only:
// API keys and API billing are never offered.
type AuthMethod struct {
	Id          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// "agent": the harness signs in itself (its page in the browser);
	// "terminal": a command to run, with what it prints shown and what the
	// user types sent to it
	Type string            `json:"type"`
	Args []string          `json:"args,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
	Meta struct {
		TerminalAuth *struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"terminal-auth,omitempty"`
	} `json:"_meta"`
}

type AuthStatus struct {
	Harness string `json:"harness"`
	// whether the harness is signed in; absent when it can't tell before a
	// prompt
	SignedIn *bool        `json:"signedIn,omitempty"`
	Methods  []AuthMethod `json:"methods"`
}

// what isn't a subscription: API keys, API billing, cloud consoles
var notSubscriptions = []string{"api-key", "api key", "apikey", "api_key", "console", "agent-platform", "vertex", "enterprise"}

func (s *Session) AuthMethods() []AuthMethod {
	var initialized struct {
		AuthMethods []AuthMethod `json:"authMethods"`
	}
	json.Unmarshal(s.Initialize, &initialized)
	methods := []AuthMethod{}
	for _, m := range initialized.AuthMethods {
		words := strings.ToLower(m.Id + " " + m.Name + " " + m.Description)
		subscription := true
		for _, not := range notSubscriptions {
			if strings.Contains(words, not) {
				subscription = false
			}
		}
		if !subscription {
			continue
		}
		if m.Type == "" {
			m.Type = "agent"
		}
		// env_var methods are API keys by another name
		if m.Type != "agent" && m.Type != "terminal" {
			continue
		}
		methods = append(methods, m)
	}
	return methods
}

func isAuthRequired(err error) bool {
	var requestErr *acp.RequestError
	return errors.As(err, &requestErr) && requestErr.Code == -32000
}

// Status starts the installed harness to read whether it is signed in, and
// how it signs in
func Status(e Entry) (AuthStatus, error) {
	status := AuthStatus{Harness: e.Id, Methods: []AuthMethod{}}
	s, cleanup, err := probe(e)
	if err != nil {
		return status, err
	}
	defer cleanup()
	status.Methods = s.AuthMethods()

	ctx, cancel := context.WithTimeout(s.ctx, startTimeout)
	defer cancel()

	if s.capabilities.Auth.Status != nil {
		answer, err := s.conn.UnstableAuthStatus(ctx, acp.UnstableAuthStatusRequest{})
		if err == nil {
			// "unknown" (or a state ACP adds later): ask for a session
			switch answer.State {
			case acp.UnstableAuthStateAuthenticated, acp.UnstableAuthStateNotRequired:
				signedIn := true
				status.SignedIn = &signedIn
				return status, nil
			case acp.UnstableAuthStateUnauthenticated:
				signedIn := false
				status.SignedIn = &signedIn
				return status, nil
			}
		}
	}

	// a harness that needs a sign-in refuses a session without one
	_, err = s.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: s.Root, McpServers: []acp.McpServer{}})
	switch {
	case err == nil:
		signedIn := true
		status.SignedIn = &signedIn
	case isAuthRequired(err):
		signedIn := false
		status.SignedIn = &signedIn
	default:
		return status, s.failed("session/new", err)
	}
	return status, nil
}

// probe starts the harness, initialized, in an empty folder
func probe(e Entry) (*Session, func(), error) {
	spec, err := Command(e)
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "fullstacked-agent-")
	if err != nil {
		return nil, nil, err
	}
	s, err := StartSession(Options{Harness: e.Id, Spec: spec, Root: dir, NoSession: true})
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	return s, func() {
		s.Close()
		os.RemoveAll(dir)
	}, nil
}

// SignIn is a sign-in running: a terminal method's process, or the harness signing
// in by itself (Process nil)
type SignIn struct {
	Method  AuthMethod
	Process *process.Process
	done    chan struct{}
	err     error
	cleanup func()
}

// StartLogin signs the installed harness in with method (one of
// Status().Methods). For a terminal method, the caller shows what Process
// prints and sends it what the user types.
func StartLogin(e Entry, methodId string) (*SignIn, error) {
	s, cleanup, err := probe(e)
	if err != nil {
		return nil, err
	}
	var method *AuthMethod
	for _, m := range s.AuthMethods() {
		if m.Id == methodId {
			method = &m
			break
		}
	}
	if method == nil {
		cleanup()
		return nil, fmt.Errorf("%s has no sign-in %q", e.Name, methodId)
	}
	login := &SignIn{Method: *method, done: make(chan struct{})}

	if method.Type == "agent" {
		login.cleanup = cleanup
		go func() {
			login.err = s.Authenticate(method.Id)
			close(login.done)
		}()
		return login, nil
	}

	// a terminal method runs the harness as it is run, with the method's
	// arguments after its own (Antigravity: `antigravity acp
	// --process-per-session --login`), or the command its _meta names
	cleanup()
	spec, err := Command(e)
	if err != nil {
		return nil, err
	}
	spec.Args = append(spec.Args, method.Args...)
	env := method.Env
	if t := method.Meta.TerminalAuth; t != nil && t.Command != "" {
		command := t.Command
		if !filepath.IsAbs(command) {
			// a bare name (opencode): next to the harness's program
			command = filepath.Join(filepath.Dir(spec.Path), command)
		}
		if _, err := os.Stat(command); err == nil {
			spec.Path = command
			spec.Args = t.Args
			if t.Env != nil {
				env = t.Env
			}
		}
	}
	for k, v := range env {
		spec.Env = append(spec.Env, k+"="+v)
	}
	if spec.Dir == "" {
		spec.Dir, _ = os.UserHomeDir()
	}
	proc, err := process.Start(spec)
	if err != nil {
		return nil, err
	}
	login.Process = proc
	go func() {
		<-proc.Done()
		if code := proc.ExitCode(); code != 0 {
			login.err = fmt.Errorf("the sign-in ended with code %d", code)
		}
		close(login.done)
	}()
	return login, nil
}

func (l *SignIn) Done() <-chan struct{} {
	return l.done
}

// Err is the sign-in's result, once Done
func (l *SignIn) Err() error {
	<-l.done
	return l.err
}

// Stop ends the sign-in (the user gave up)
func (l *SignIn) Stop() {
	if l.Process != nil {
		l.Process.Kill(process.KillGrace)
	}
	if l.cleanup != nil {
		l.cleanup()
	}
	select {
	case <-l.done:
	case <-time.After(process.KillGrace + time.Second):
	}
}

// release frees the harness started for an agent sign-in, once Done
func (l *SignIn) release() {
	if l.cleanup != nil {
		l.cleanup()
	}
}
