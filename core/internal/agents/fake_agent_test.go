package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/coder/acp-go-sdk"
)

// fakeAgent is the harness of the tests: the test binary run with
// AGENTS_HELPER=fake. Each prompt's text is a command:
//
//	hello            answers "hi"
//	permission       asks a permission, answers with the option chosen
//	elicit           asks a question (a form), answers with the action
//	write <path>     writes "written" to path (fs/write_text_file)
//	read <path>      reads path (fs/read_text_file), answers its content
//	files            answers what it was told of the files attached
//	mcp              answers the MCP servers of the session
//	unknown          sends a notification and a request ACP doesn't know
//	wait             waits until the turn is cancelled
//	crash            exits with code 3
type fakeAgent struct {
	conn *acp.AgentSideConnection
	out  *lockedWriter

	mutex  sync.Mutex
	mode   string
	mcp    []acp.McpServer
	cancel context.CancelFunc
}

type lockedWriter struct {
	mutex sync.Mutex
	w     io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.w.Write(p)
}

func runFakeAgent() {
	out := &lockedWriter{w: os.Stdout}
	agent := &fakeAgent{out: out, mode: "auto"}
	agent.conn = acp.NewAgentSideConnection(agent, out, os.Stdin)
	fmt.Fprintln(os.Stderr, "fake agent ready")
	<-agent.conn.Done()
}

func (a *fakeAgent) Initialize(ctx context.Context, p acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersionNumber,
		AgentInfo:       &acp.Implementation{Name: "fake", Version: "1"},
		AgentCapabilities: acp.AgentCapabilities{
			LoadSession:     true,
			McpCapabilities: acp.McpCapabilities{Http: os.Getenv("AGENTS_MCP") == "http"},
		},
		AuthMethods: []acp.AuthMethod{},
	}, nil
}

func (a *fakeAgent) modes() *acp.SessionModeState {
	return &acp.SessionModeState{
		AvailableModes: []acp.SessionMode{{Id: "ask", Name: "Ask"}, {Id: "auto", Name: "Auto"}},
		CurrentModeId:  acp.SessionModeId(a.mode),
	}
}

func (a *fakeAgent) NewSession(ctx context.Context, p acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	a.mcp = p.McpServers
	return acp.NewSessionResponse{SessionId: "fake-1", Modes: a.modes()}, nil
}

func (a *fakeAgent) LoadSession(ctx context.Context, p acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	a.mcp = p.McpServers
	// replays the history, as harnesses do
	a.say(ctx, p.SessionId, "replayed "+string(p.SessionId))
	return acp.LoadSessionResponse{Modes: a.modes()}, nil
}

func (a *fakeAgent) SetSessionMode(ctx context.Context, p acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	if p.ModeId != "ask" && p.ModeId != "auto" {
		return acp.SetSessionModeResponse{}, acp.NewInvalidParams(map[string]any{"mode": p.ModeId})
	}
	a.mutex.Lock()
	a.mode = string(p.ModeId)
	a.mutex.Unlock()
	return acp.SetSessionModeResponse{}, nil
}

// says it even once the turn is cancelled, as harnesses do
func (a *fakeAgent) say(ctx context.Context, session acp.SessionId, text string) {
	a.conn.SessionUpdate(context.Background(), acp.SessionNotification{SessionId: session, Update: acp.UpdateAgentMessageText(text)})
}

func (a *fakeAgent) Prompt(ctx context.Context, p acp.PromptRequest) (acp.PromptResponse, error) {
	// the command is the last block: a briefing may come first
	text := ""
	if n := len(p.Prompt); n > 0 && p.Prompt[n-1].Text != nil {
		text = p.Prompt[n-1].Text.Text
	}
	command, arg, _ := strings.Cut(text, " ")
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.mutex.Lock()
	a.cancel = cancel
	a.mutex.Unlock()

	end := acp.PromptResponse{StopReason: acp.StopReasonEndTurn}
	switch command {
	case "hello":
		a.say(ctx, p.SessionId, "hi")

	case "mcp":
		servers, _ := json.Marshal(a.mcp)
		a.say(ctx, p.SessionId, string(servers))

	case "blocks":
		first := ""
		if p.Prompt[0].Text != nil {
			first = p.Prompt[0].Text.Text
		}
		a.say(ctx, p.SessionId, fmt.Sprintf("%d %s", len(p.Prompt), first))

	case "files":
		for _, block := range p.Prompt {
			if block.Text != nil && strings.HasPrefix(block.Text.Text, filesStart) {
				a.say(ctx, p.SessionId, block.Text.Text)
			}
		}

	case "permission":
		answer, err := a.conn.RequestPermission(ctx, acp.RequestPermissionRequest{
			SessionId: p.SessionId,
			ToolCall:  acp.ToolCallUpdate{ToolCallId: "call-1"},
			Options: []acp.PermissionOption{
				{OptionId: "yes", Name: "Yes", Kind: acp.PermissionOptionKindAllowOnce},
				{OptionId: "no", Name: "No", Kind: acp.PermissionOptionKindRejectOnce},
			},
		})
		switch {
		case err != nil:
			a.say(ctx, p.SessionId, "error "+err.Error())
		case answer.Outcome.Selected != nil:
			a.say(ctx, p.SessionId, "chose "+string(answer.Outcome.Selected.OptionId))
		default:
			a.say(ctx, p.SessionId, "cancelled")
			end.StopReason = acp.StopReasonCancelled
		}

	case "elicit":
		var request acp.CreateElicitationRequest
		json.Unmarshal([]byte(`{"mode":"form","message":"Your name?","requestedSchema":{"type":"object","properties":{"name":{"type":"string"}}},"sessionId":"`+string(p.SessionId)+`"}`), &request)
		answer, err := a.conn.CreateElicitation(ctx, request)
		switch {
		case err != nil:
			a.say(ctx, p.SessionId, "error "+err.Error())
		case answer.Accept != nil:
			content, _ := json.Marshal(answer.Accept.Content)
			a.say(ctx, p.SessionId, "accepted "+string(content))
		default:
			a.say(ctx, p.SessionId, "not accepted")
		}

	case "write":
		_, err := a.conn.WriteTextFile(ctx, acp.WriteTextFileRequest{SessionId: p.SessionId, Path: arg, Content: "written"})
		a.say(ctx, p.SessionId, result(err))

	case "read":
		read, err := a.conn.ReadTextFile(ctx, acp.ReadTextFileRequest{SessionId: p.SessionId, Path: arg})
		if err == nil {
			a.say(ctx, p.SessionId, "content "+read.Content)
		} else {
			a.say(ctx, p.SessionId, result(err))
		}

	case "unknown":
		// written as is: no ACP method for them
		fmt.Fprintln(a.out, `{"jsonrpc":"2.0","method":"x/notice","params":{"n":1}}`)
		fmt.Fprintln(a.out, `{"jsonrpc":"2.0","id":"x-1","method":"x/ask","params":{"q":"?"}}`)
		a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: acp.UpdateAgentMessageText("sent")})

	case "wait":
		<-ctx.Done()
		end.StopReason = acp.StopReasonCancelled

	case "crash":
		os.Exit(3)
	}
	return end, nil
}

func result(err error) string {
	if err != nil {
		return "error " + err.Error()
	}
	return "ok"
}

func (a *fakeAgent) Cancel(ctx context.Context, p acp.CancelNotification) error {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
	return nil
}

func (a *fakeAgent) Authenticate(ctx context.Context, p acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}

func (a *fakeAgent) Logout(ctx context.Context, p acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (a *fakeAgent) CloseSession(ctx context.Context, p acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, nil
}

func (a *fakeAgent) DeleteSession(ctx context.Context, p acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, nil
}

func (a *fakeAgent) ListSessions(ctx context.Context, p acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.ListSessionsResponse{}, nil
}

func (a *fakeAgent) ResumeSession(ctx context.Context, p acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	return acp.ResumeSessionResponse{}, nil
}

func (a *fakeAgent) SetSessionConfigOption(ctx context.Context, p acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	return acp.SetSessionConfigOptionResponse{}, nil
}
