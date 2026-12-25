package agents

import (
	"encoding/json"
	"os"
	"testing"
)

// AGENTS_E2E_STATUS=1 prints whether each installed harness is signed in, and
// its sign-in methods
func TestSignInStatus(t *testing.T) {
	if os.Getenv("AGENTS_E2E_STATUS") == "" {
		t.Skip("AGENTS_E2E_STATUS not set")
	}
	useNodeOnPath(t)
	for _, e := range Harnesses() {
		if _, found := Find(e); !found {
			continue
		}
		st, err := Status(e)
		methods := []string{}
		for _, m := range st.Methods {
			methods = append(methods, m.Type+":"+m.Id)
		}
		signed := "unknown"
		if st.SignedIn != nil {
			b, _ := json.Marshal(*st.SignedIn)
			signed = string(b)
		}
		t.Logf("%s signedIn=%s methods=%v err=%v", e.Id, signed, methods, err)
	}
}
