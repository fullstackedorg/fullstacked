package agents

import (
	"strings"
	"testing"

	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
)

func liveContext(t *testing.T, root string) *types.Context {
	t.Helper()
	id := store.NewContext(root, t.TempDir(), false)
	t.Cleanup(func() { store.EndContext(id) })
	ctx, _ := store.GetContext(id)
	return ctx
}

// No context reaches a session another one started, even knowing its id:
// not to read it, answer it, prompt it, change it or end it
func TestSessionsBelongToTheirContext(t *testing.T) {
	project := t.TempDir()
	owner := liveContext(t, project)
	other := liveContext(t, t.TempDir())
	sameFolder := liveContext(t, project)

	s := startFake(t, Options{})
	Register(s, owner, false)

	if _, ok := Reach(owner, s.Id); !ok {
		t.Fatal("its own context doesn't reach it")
	}
	for name, ctx := range map[string]*types.Context{"another project": other, "the same folder, owner alive": sameFolder} {
		if _, ok := Reach(ctx, s.Id); ok {
			t.Errorf("%s reached it", name)
		}
		for _, listed := range Of(ctx) {
			if listed.Id == s.Id {
				t.Errorf("%s lists it", name)
			}
		}
		for fn := Events; fn <= Authenticate; fn++ {
			if fn == Sessions {
				continue
			}
			data := []types.DeserializedData{
				{Type: types.STRING, Data: s.Id},
				{Type: types.STRING, Data: "x"},
				{Type: types.STRING, Data: "{}"},
			}
			if fn == Answer {
				data[1] = types.DeserializedData{Type: types.NUMBER, Data: float64(1)}
			}
			response := &types.CoreCallResponse{}
			err := Switch(ctx, types.CoreCallHeader{Fn: fn}, data, response)
			if err == nil || !strings.Contains(err.Error(), "no session") || response.Stream != nil {
				t.Errorf("%s, function %d: %v", name, fn, err)
			}
		}
	}
	select {
	case <-s.Done():
		t.Fatal("another context ended it")
	default:
	}

	// its context ended: the same project, reopened, takes it; others still don't
	store.EndContext(owner.Id)
	if _, ok := Reach(other, s.Id); ok {
		t.Fatal("another project took it")
	}
	if _, ok := Reach(sameFolder, s.Id); !ok {
		t.Fatal("the same project, reopened, doesn't reach it")
	}
	// and from then on it's that context's only
	third := liveContext(t, project)
	if _, ok := Reach(third, s.Id); ok {
		t.Fatal("a third context of the folder took it while the second holds it")
	}
}

// A context that took a stale id (ids are reused) is another context
func TestReusedContextIdIsAnotherContext(t *testing.T) {
	s := startFake(t, Options{})
	Register(s, &types.Context{Id: 77, Serial: 1, Directories: types.ContextDirectories{Root: "/a"}}, false)
	if _, ok := Reach(&types.Context{Id: 77, Serial: 2, Directories: types.ContextDirectories{Root: "/b"}}, s.Id); ok {
		t.Fatal("a context that reused the id reached it")
	}
}
