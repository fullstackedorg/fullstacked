package agents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/coder/acp-go-sdk"
)

// client answers what the harness asks of the core over ACP. Questions for
// the user become request events (Session.ask); files are served inside the
// session's root.
type client struct {
	session *Session
}

var _ acp.Client = (*client)(nil)

// session/update is recorded by the tap, as the harness sent it
func (c *client) SessionUpdate(ctx context.Context, params acp.SessionNotification) error {
	return nil
}

func (c *client) RequestPermission(ctx context.Context, params acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	answer := acp.RequestPermissionResponse{}
	err := c.session.ask(ctx, acp.ClientMethodSessionRequestPermission, params, &answer)
	return answer, err
}

func (c *client) CreateElicitation(ctx context.Context, params acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	answer := acp.CreateElicitationResponse{}
	err := c.session.ask(ctx, acp.ClientMethodElicitationCreate, params, &answer)
	return answer, err
}

// recorded by the tap
func (c *client) CompleteElicitation(ctx context.Context, params acp.CompleteElicitationNotification) error {
	return nil
}

func (c *client) ReadTextFile(ctx context.Context, params acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	path, err := c.session.readable(params.Path)
	if err != nil {
		return acp.ReadTextFileResponse{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return acp.ReadTextFileResponse{}, err
	}
	content := string(data)

	// line is 1-based, limit counts lines
	if params.Line != nil || params.Limit != nil {
		lines := strings.Split(content, "\n")
		start := 0
		if params.Line != nil && *params.Line > 0 {
			start = int(min(*params.Line-1, int64(len(lines))))
		}
		end := len(lines)
		if params.Limit != nil && *params.Limit > 0 {
			end = start + int(min(*params.Limit, int64(end-start)))
		}
		content = strings.Join(lines[start:end], "\n")
	}

	return acp.ReadTextFileResponse{Content: content}, nil
}

func (c *client) WriteTextFile(ctx context.Context, params acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	path, err := c.session.inside(params.Path)
	if err != nil {
		return acp.WriteTextFileResponse{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return acp.WriteTextFileResponse{}, err
	}
	return acp.WriteTextFileResponse{}, os.WriteFile(path, []byte(params.Content), 0o644)
}

// No terminal is offered (initialize says so): a harness runs its commands
// with its own tools.
var errNoTerminal = errors.New("terminals are not offered by this client")

func (c *client) CreateTerminal(ctx context.Context, params acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, errNoTerminal
}

func (c *client) KillTerminal(ctx context.Context, params acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, errNoTerminal
}

func (c *client) TerminalOutput(ctx context.Context, params acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, errNoTerminal
}

func (c *client) ReleaseTerminal(ctx context.Context, params acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, errNoTerminal
}

func (c *client) WaitForTerminalExit(ctx context.Context, params acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, errNoTerminal
}

// Extension methods ("_name"): recorded by the tap, answered "not found"
func (c *client) HandleExtensionMethod(ctx context.Context, method string, params json.RawMessage) (any, error) {
	return nil, acp.NewMethodNotFound(method)
}
