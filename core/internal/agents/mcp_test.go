package agents

import "testing"

func TestMcpServers(t *testing.T) {
	servers := []McpServer{{
		Name:    "host",
		Url:     "https://example.test/mcp",
		Headers: map[string]string{"X-Two": "2", "Authorization": "Bearer x"},
	}}
	const given = `[{"headers":[{"name":"Authorization","value":"Bearer x"},{"name":"X-Two","value":"2"}],"name":"host","type":"http","url":"https://example.test/mcp"}]`

	asked := func(options Options) string {
		t.Helper()
		options.McpServers = servers
		s := startFake(t, options)
		r := &reader{t: t, session: s}
		if options.Load != "" {
			r.said() // the replayed history
		}
		prompt(t, s, "mcp")
		return r.said()
	}

	// a harness that takes none over HTTP would refuse the session
	if got := asked(Options{}); got != "[]" {
		t.Fatalf("without HTTP: %s", got)
	}
	t.Setenv("AGENTS_MCP", "http")
	if got := asked(Options{}); got != given {
		t.Fatalf("new session: %s", got)
	}
	if got := asked(Options{Load: "fake-1"}); got != given {
		t.Fatalf("loaded session: %s", got)
	}
}
