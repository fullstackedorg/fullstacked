package agents

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The harnesses installed on this computer, given an MCP server that needs a
// header. Opt-in (AGENTS_E2E_MCP=claude,codex or all); no prompt is sent.
func TestHarnessesUseTheMcpServers(t *testing.T) {
	asked := os.Getenv("AGENTS_E2E_MCP")
	if asked == "" {
		t.Skip("AGENTS_E2E_MCP not set")
	}
	value := rand.Text()
	secret := "Bearer " + value
	for _, e := range Harnesses() {
		if _, installed := Find(e); !installed || asked != "all" && !strings.Contains(asked, e.Id) {
			continue
		}
		t.Run(e.Id, func(t *testing.T) {
			useNodeOnPath(t)
			signedIn := make(chan string, 100)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				signedIn <- r.Header.Get("Authorization")
				var m struct {
					Id     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				json.NewDecoder(r.Body).Decode(&m)
				if m.Id == nil {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				result := `{"tools":[]}`
				if m.Method == "initialize" {
					result = `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"e2e","version":"1"}}`
				}
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(m.Id) + `,"result":` + result + `}`))
			}))
			defer server.Close()

			s, err := startHarness(e.Id, "", Options{
				Root: t.TempDir(),
				McpServers: []McpServer{{
					Name:    "fullstacked-e2e",
					Url:     server.URL + "/mcp",
					Headers: map[string]string{"Authorization": secret},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if !s.capabilities.McpCapabilities.Http {
				t.Skip("takes no MCP server over HTTP")
			}
			select {
			case got := <-signedIn:
				if got != secret {
					t.Errorf("the server got %q", got)
				}
			case <-time.After(30 * time.Second):
				t.Error("the server wasn't asked")
			}
			processes, err := exec.Command("ps", "-axww", "-o", "command").Output()
			if err != nil {
				t.Skipf("the processes can't be listed: %v", err)
			}
			if strings.Contains(string(processes), value) {
				t.Error("the header is on a command line, which every user of the computer can read")
			}
		})
	}
}
