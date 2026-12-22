package agents

import (
	"testing"

	"fullstackedorg/fullstacked/types"
)

// Every context reaches the module: the shell (a host context) and a project
// started with run alike
func TestBridgeServesEveryContext(t *testing.T) {
	needsProcesses(t)
	for _, ctx := range []*types.Context{{Id: 1, Host: true}, {Id: 9}} {
		response := &types.CoreCallResponse{}
		if err := Switch(ctx, types.CoreCallHeader{Fn: List}, nil, response); err != nil {
			t.Fatalf("context %d: %v", ctx.Id, err)
		}
		list, ok := response.Data.([]HarnessInfo)
		if !ok || len(list) != len(Harnesses()) {
			t.Fatalf("context %d got %#v", ctx.Id, response.Data)
		}
	}
}

// A harness is named by its catalog id: a program path is never started
func TestBridgeStartsOnlyCatalogHarnesses(t *testing.T) {
	err := Switch(&types.Context{Id: 9}, types.CoreCallHeader{Fn: Start},
		[]types.DeserializedData{{Type: types.STRING, Data: "/bin/sh"}, {Type: types.STRING, Data: "/"}}, &types.CoreCallResponse{})
	if err == nil {
		t.Fatal("a program outside of the catalog was started")
	}
}

// A sandboxed Mac app can't run what it downloads: every function refuses
func TestBridgeRefusesWhereProgramsCantRun(t *testing.T) {
	t.Setenv("APP_SANDBOX_CONTAINER_ID", "org.fullstacked.test")
	for fn := List; fn <= Login; fn++ {
		response := &types.CoreCallResponse{}
		err := Switch(&types.Context{Id: 1, Host: true}, types.CoreCallHeader{Fn: fn}, nil, response)
		if err == nil || response.Stream != nil || response.Data != nil {
			t.Errorf("function %d answered in the sandbox: %v %+v", fn, err, response)
		}
	}
}
