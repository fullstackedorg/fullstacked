package links

import (
	"encoding/json"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cases := []struct {
		raw     string
		action  string
		project string
		param   string
	}{
		{"fullstacked:///run/cloud?project=p&authority=A", "run", "cloud", "p"},
		{"fullstacked://open/tools/dock%20returns?project=p", "open", "tools/dock returns", "p"},
		{"fullstacked:///command/ls%20-l", "command", "", ""},
		{"fullstacked:///cloud/reset-autolaunch?project=p#x", "cloud", "", "p"},
		{"fullstacked:///open/../etc?project=p", "open", "", "p"},
	}
	for _, c := range cases {
		link, ok := Parse(c.raw)
		if !ok || link.Action != c.action || link.Project != c.project || link.Params.Get("project") != c.param {
			t.Fatalf("%s: %+v %v", c.raw, link, ok)
		}
	}
	if _, ok := Parse("https://example.com"); ok {
		t.Fatal("parsed a web link")
	}
}

func TestClaimMatch(t *testing.T) {
	link, _ := Parse("fullstacked:///run/cloud?project=p&authority=https%3A%2F%2FSSO.acme")
	cases := []struct {
		claim Claim
		score int
	}{
		{Claim{}, 0},
		{Claim{Action: "run"}, 1},
		{Claim{Action: "open"}, -1},
		{Claim{Project: "cloud"}, 1},
		{Claim{Project: "./cloud/"}, 1},
		{Claim{Project: "demo"}, -1},
		{Claim{Project: "cloud", Params: map[string]string{"authority": "https://sso.ACME"}}, 2},
		{Claim{Params: map[string]string{"authority": "https://other"}}, -1},
		// claimed as "": the link must not carry it
		{Claim{Params: map[string]string{"dock": ""}}, 1},
		{Claim{Params: map[string]string{"authority": ""}}, -1},
	}
	for _, c := range cases {
		if got := c.claim.match(link); got != c.score {
			t.Fatalf("%+v: %d, want %d", c.claim, got, c.score)
		}
	}
}

// a projects root with a shell's and two cloud client windows' roots
func setup(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"cloud", "demo"} {
		os.MkdirAll(filepath.Join(root, dir), 0o755)
	}
	previous := store.HostRoot
	store.HostRoot = root
	recentMutex.Lock()
	recent = map[string]time.Time{}
	recentMutex.Unlock()
	deliver, queue, open := deliverDeepLink, queueDeepLink, OnOpenWindow
	t.Cleanup(func() {
		store.HostRoot = previous
		deliverDeepLink, queueDeepLink, OnOpenWindow = deliver, queue, open
	})
	return root
}

// a main context with a loaded page (not waiting for a link) and the
// deeplink plugins given as their registration data
func window(t *testing.T, root string, plugins ...any) *types.Context {
	t.Helper()
	id := store.NewHostContext(root, root, false)
	t.Cleanup(func() { store.EndContext(id) })
	ctx, _ := store.GetContext(id)
	store.OpenControlStream(ctx, 1)
	ctx.PluginsMutex = &sync.Mutex{}
	ctx.Plugins = map[uint8]*types.ContextPlugin{}
	for i, data := range plugins {
		raw, _ := json.Marshal(data)
		ctx.Plugins[uint8(i+1)] = &types.ContextPlugin{
			Id:   uint8(i + 1),
			Type: types.PluginTypeDeepLink,
			Data: types.DeserializedRawObject{Data: raw},
		}
	}
	return ctx
}

func client(authority string) map[string]any {
	return map[string]any{"claims": Claims{
		Prefers: []Claim{{Project: "cloud", Params: map[string]string{"authority": authority}}},
		Allows:  []Claim{{Project: "cloud"}},
	}}
}

func ids(candidates []candidate) []uint8 {
	var out []uint8
	for _, c := range candidates {
		out = append(out, c.ctx.Id)
	}
	return out
}

func chosen(t *testing.T, raw string) []uint8 {
	t.Helper()
	link, ok := Parse(raw)
	if !ok {
		t.Fatal(raw)
	}
	return ids(Choose(link))
}

func TestTheWindowOfTheLinksAuthorityFirst(t *testing.T) {
	root := setup(t)
	cloud := filepath.Join(root, "cloud")
	a := window(t, cloud, client("https://a"))
	b := window(t, cloud, client("https://b"))

	if got := chosen(t, "fullstacked:///run/cloud?project=p&authority=https%3A%2F%2Fb"); len(got) != 2 || got[0] != b.Id {
		t.Fatalf("authority b: %v", got)
	}
	if got := chosen(t, "fullstacked:///run/cloud?project=p&authority=https%3A%2F%2Fa"); got[0] != a.Id {
		t.Fatalf("authority a: %v", got)
	}

	// no window on that authority: any client window, the one focused last
	store.Focused(b)
	store.Focused(a)
	if got := chosen(t, "fullstacked:///run/cloud?authority=https%3A%2F%2Fc"); len(got) != 2 || got[0] != a.Id {
		t.Fatalf("other authority, a focused last: %v", got)
	}
	store.Focused(b)
	if got := chosen(t, "fullstacked:///run/cloud?authority=https%3A%2F%2Fc"); got[0] != b.Id {
		t.Fatalf("other authority, b focused last: %v", got)
	}
}

// a link reaches the main contexts whose root holds its project, and the
// claims they declare; nothing else
func TestOnlyContextsThatMayTakeTheLink(t *testing.T) {
	root := setup(t)
	clientWindow := window(t, filepath.Join(root, "cloud"), client("https://a"))

	// demo is not in the client's root
	if got := chosen(t, "fullstacked:///open/demo"); len(got) != 0 {
		t.Fatalf("out of the client's root: %v", got)
	}
	if Open("fullstacked:///open/demo") != -1 {
		t.Fatal("no context: the host opens a window")
	}
	// the client claims no command links
	if got := chosen(t, "fullstacked:///command/ls"); len(got) != 0 {
		t.Fatalf("command link: %v", got)
	}

	// the shell (every project) with a plugin from before claims: last
	shell := window(t, root, map[string]any{})
	if got := chosen(t, "fullstacked:///open/demo"); len(got) != 1 || got[0] != shell.Id {
		t.Fatalf("shell: %v", got)
	}
	if got := chosen(t, "fullstacked:///run/cloud?authority=https%3A%2F%2Fa"); len(got) != 2 || got[0] != clientWindow.Id {
		t.Fatalf("the client's claim before the shell: %v", got)
	}
}

func TestAWindowStillLoadingTakesTheLinkAndThoseLikeIt(t *testing.T) {
	root := setup(t)
	id := store.NewHostContext(root, root, false)
	t.Cleanup(func() { store.EndContext(id) })
	loading, _ := store.GetContext(id)

	var queued []string
	queueDeepLink = func(ctx *types.Context, link string) { queued = append(queued, link) }

	first := "fullstacked:///run/demo?dock=3"
	candidates := Choose(mustParse(t, first))
	if len(candidates) != 1 || candidates[0].ctx != loading || !candidates[0].queue {
		t.Fatalf("loading window: %+v", candidates)
	}
	deliver(first, candidates)

	// the same pin again, before the page registers its claims
	again := "fullstacked:///run/demo?dock=3&x=1"
	candidates = Choose(mustParse(t, again))
	if len(candidates) != 1 || candidates[0].ctx != loading {
		t.Fatalf("a link like the one it took: %+v", candidates)
	}
	deliver(again, candidates)
	// another pin opens a window of its own
	if got := Choose(mustParse(t, "fullstacked:///run/demo?dock=4")); len(got) != 0 {
		t.Fatalf("another pin: %v", ids(got))
	}
	if len(queued) != 2 || queued[0] != first || queued[1] != again {
		t.Fatalf("queued: %v", queued)
	}
}

func mustParse(t *testing.T, raw string) Link {
	t.Helper()
	link, ok := Parse(raw)
	if !ok {
		t.Fatal(raw)
	}
	return link
}

func TestADeclinedLinkGoesToTheNextThenANewWindow(t *testing.T) {
	root := setup(t)
	cloud := filepath.Join(root, "cloud")
	a := window(t, cloud, client("https://a"))
	b := window(t, cloud, client("https://b"))

	var asked []uint8
	answers := map[uint8]bool{}
	deliverDeepLink = func(ctx *types.Context, link string, timeout time.Duration) bool {
		asked = append(asked, ctx.Id)
		return answers[ctx.Id]
	}
	var opened []string
	OnOpenWindow = func(link string) { opened = append(opened, link) }

	link := "fullstacked:///run/cloud?authority=https%3A%2F%2Fb"
	answers[a.Id] = true
	deliver(link, Choose(mustParse(t, link)))
	if len(asked) != 2 || asked[0] != b.Id || asked[1] != a.Id || len(opened) != 0 {
		t.Fatalf("b declined, a took it: asked %v, opened %v", asked, opened)
	}

	asked, answers = nil, map[uint8]bool{}
	deliver(link, Choose(mustParse(t, link)))
	if len(asked) != 2 || len(opened) != 1 || opened[0] != link {
		t.Fatalf("both declined: asked %v, opened %v", asked, opened)
	}
}

func TestTheSameLinkTwiceIsOpenedOnce(t *testing.T) {
	root := setup(t)
	window(t, filepath.Join(root, "cloud"), client("https://a"))

	delivered := make(chan string, 4)
	deliverDeepLink = func(ctx *types.Context, link string, timeout time.Duration) bool {
		delivered <- link
		return true
	}

	link := "fullstacked:///run/cloud?authority=https%3A%2F%2Fa"
	if Open(link) != 0 || Open(link) != 0 {
		t.Fatal("routed links answer 0")
	}
	<-delivered
	select {
	case again := <-delivered:
		t.Fatalf("delivered twice: %s", again)
	case <-time.After(100 * time.Millisecond):
	}
}

// a pin tapped while its project runs (pin.resume): the project's windows,
// by their claims, each declining in turn; -1 asks for a new one
func TestAPinGoesToTheRunningWindowOfItsAuthorityElseANewOne(t *testing.T) {
	root := setup(t)
	cloud := filepath.Join(root, "cloud")
	fsc := window(t, cloud, map[string]any{"claims": Claims{
		Prefers: []Claim{{Project: "cloud", Params: map[string]string{"authority": "", "ath": ""}}},
		Allows:  []Claim{{Project: "cloud"}},
	}})
	acme := window(t, cloud, map[string]any{"claims": Claims{
		Prefers: []Claim{{Project: "cloud", Params: map[string]string{"ath": "acme"}}},
		Allows:  []Claim{{Project: "cloud"}},
	}})
	var asked []uint8
	declines := map[uint8]bool{}
	deliverDeepLink = func(ctx *types.Context, link string, timeout time.Duration) bool {
		asked = append(asked, ctx.Id)
		return !declines[ctx.Id]
	}
	running := []*types.Context{fsc, acme}

	if got := Resume("fullstacked:///run/cloud?ath=acme", running); got != int(acme.Id) {
		t.Fatalf("the acme window first: %d, asked %v", got, asked)
	}
	asked = nil
	if got := Resume("fullstacked:///run/cloud", running); got != int(fsc.Id) || len(asked) != 1 {
		t.Fatalf("no authority: FullStacked Cloud's window: %d, asked %v", got, asked)
	}

	// only FullStacked Cloud's window runs, and declines another authority's pin
	asked, declines = nil, map[uint8]bool{fsc.Id: true}
	if got := Resume("fullstacked:///run/cloud?ath=chicoine", []*types.Context{fsc}); got != -1 {
		t.Fatalf("declined: a new window, got %d", got)
	}

	// a project without a deeplink plugin yet keeps the link for its first
	var queued []string
	queueDeepLink = func(ctx *types.Context, link string) { queued = append(queued, link) }
	bare := window(t, filepath.Join(root, "demo"))
	if got := Resume("fullstacked:///run/demo?x=1", []*types.Context{bare}); got != int(bare.Id) || len(queued) != 1 {
		t.Fatalf("queued for the project: %d %v", got, queued)
	}
	if Resume("fullstacked:///run/demo", nil) != -1 {
		t.Fatal("not running")
	}
}
