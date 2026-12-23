package agents

import (
	"maps"
	"slices"

	"github.com/coder/acp-go-sdk"
)

// McpServer is a server of tools (Model Context Protocol, over HTTP) that the
// agent's host gives to its harnesses, on top of those the user set up
type McpServer struct {
	// a harness refuses a name its own settings already have
	Name string `json:"name"`
	Url  string `json:"url"`
	// sent with every request, to sign in for example. The harness gets them:
	// they are as private as what it can read
	Headers map[string]string `json:"headers"`
}

// mcpServers are the ones for session/new and session/load: none for a harness
// that can't use HTTP ones, it refuses the session otherwise
func (s *Session) mcpServers(servers []McpServer) []acp.McpServer {
	list := []acp.McpServer{}
	if !s.capabilities.McpCapabilities.Http {
		return list
	}
	for _, server := range servers {
		headers := []acp.HttpHeader{}
		for _, name := range slices.Sorted(maps.Keys(server.Headers)) {
			headers = append(headers, acp.HttpHeader{Name: name, Value: server.Headers[name]})
		}
		list = append(list, acp.McpServer{Http: &acp.McpServerHttpInline{
			Type:    "http",
			Name:    server.Name,
			Url:     server.Url,
			Headers: headers,
		}})
	}
	return list
}
