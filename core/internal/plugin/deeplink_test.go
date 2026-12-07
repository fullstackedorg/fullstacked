package plugin

import (
	"fmt"
	"fullstackedorg/fullstacked/types"
	"reflect"
	"sync"
	"testing"
	"time"
)

func newDeepLinkContext() *types.Context {
	return &types.Context{PendingDeepLinksMutex: &sync.Mutex{}}
}

func useClock(t *testing.T, start time.Time) func(time.Duration) {
	current := start
	now = func() time.Time { return current }
	t.Cleanup(func() { now = time.Now })
	return func(d time.Duration) { current = current.Add(d) }
}

func TestDeepLinkWithoutPluginIsQueued(t *testing.T) {
	useClock(t, time.Unix(1000, 0))
	ctx := newDeepLinkContext()

	if called := TriggerDeepLink(ctx, "fullstacked:///command/a"); called != 0 {
		t.Fatalf("called %d plugins, want 0", called)
	}
	TriggerDeepLink(ctx, "fullstacked:///command/b")

	got := takePendingDeepLinks(ctx)
	want := []string{"fullstacked:///command/a", "fullstacked:///command/b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pending = %v, want %v", got, want)
	}
	if again := takePendingDeepLinks(ctx); len(again) != 0 {
		t.Fatalf("pending delivered twice: %v", again)
	}
}

func TestPendingDeepLinksKeepTheMostRecent(t *testing.T) {
	useClock(t, time.Unix(1000, 0))
	ctx := newDeepLinkContext()

	for i := 0; i < maxPendingDeepLinks+3; i++ {
		queueDeepLink(ctx, fmt.Sprintf("link-%d", i))
	}

	got := takePendingDeepLinks(ctx)
	if len(got) != maxPendingDeepLinks || got[0] != "link-3" {
		t.Fatalf("pending = %v, want the last %d links", got, maxPendingDeepLinks)
	}
}

func TestPendingDeepLinksExpire(t *testing.T) {
	advance := useClock(t, time.Unix(1000, 0))
	ctx := newDeepLinkContext()

	queueDeepLink(ctx, "old")
	advance(pendingDeepLinkTTL - time.Second)
	queueDeepLink(ctx, "recent")
	advance(2 * time.Second)

	if got := takePendingDeepLinks(ctx); !reflect.DeepEqual(got, []string{"recent"}) {
		t.Fatalf("pending = %v, want [recent]", got)
	}
}

func TestPruneFreesExpiredDeepLinks(t *testing.T) {
	advance := useClock(t, time.Unix(1000, 0))
	ctx := newDeepLinkContext()

	queueDeepLink(ctx, "never delivered")
	advance(pendingDeepLinkTTL + time.Second)
	prunePendingDeepLinks(ctx)

	if ctx.PendingDeepLinks != nil {
		t.Fatalf("pending = %v, want nil", ctx.PendingDeepLinks)
	}
}

// a context with a deeplink plugin per answer: the handlers' returns, nil
// for a handler that never answers
func deepLinkPluginsAnswering(t *testing.T, answers ...[]types.DeserializedData) *types.Context {
	t.Helper()
	ctx := newPluginContext()
	openPluginStream(ctx, 1, false)
	byId := map[uint8][]types.DeserializedData{}
	for _, answer := range answers {
		id, err := registerPlugin(ctx, types.PluginTypeDeepLink, "d", types.DeserializedRawObject{}, 1)
		if err != nil {
			t.Fatal(err)
		}
		byId[id] = answer
	}
	original := callPlugin
	t.Cleanup(func() { callPlugin = original })
	callPlugin = func(ctx *types.Context, id uint8, data []types.SerializableData) ([]types.DeserializedData, error) {
		if len(data) != 2 || data[1] != true {
			t.Errorf("a link from the OS is offered (url, true), got %v", data)
		}
		answer := byId[id]
		if answer == nil {
			time.Sleep(time.Second)
		}
		return answer, nil
	}
	return ctx
}

var (
	declines   = []types.DeserializedData{{Type: types.BOOLEAN, Data: false}}
	handles    = []types.DeserializedData{{Type: types.BOOLEAN, Data: true}}
	noValue    = []types.DeserializedData{{Type: types.UNDEFINED}}
	neverHears = []types.DeserializedData(nil)
)

// false declines; anything else, a handler written before routing included
// (it returns nothing), handles the link
func TestDeliverDeepLinkAnswers(t *testing.T) {
	const timeout = 200 * time.Millisecond
	cases := []struct {
		name    string
		answers [][]types.DeserializedData
		handled bool
	}{
		{"declines", [][]types.DeserializedData{declines}, false},
		{"handles", [][]types.DeserializedData{handles}, true},
		{"returns nothing", [][]types.DeserializedData{noValue}, true},
		{"one of two handles", [][]types.DeserializedData{declines, handles}, true},
		{"never answers", [][]types.DeserializedData{neverHears}, false},
		{"no plugin", nil, false},
	}
	for _, c := range cases {
		ctx := deepLinkPluginsAnswering(t, c.answers...)
		if got := DeliverDeepLink(ctx, "fullstacked:///run/cloud", timeout); got != c.handled {
			t.Fatalf("%s: handled %v", c.name, got)
		}
	}
}

func TestUpdateReplacesAPluginsClaims(t *testing.T) {
	ctx := deepLinkPluginsAnswering(t, handles)
	claims := types.DeserializedRawObject{Data: []byte(`{"claims":{"allows":[{"project":"cloud"}]}}`)}
	response := types.CoreCallResponse{}
	err := Switch(ctx, types.CoreCallHeader{Fn: Update}, []types.DeserializedData{
		{Type: types.NUMBER, Data: float64(1)},
		{Type: types.OBJECT, Data: claims},
	}, &response)
	if err != nil {
		t.Fatal(err)
	}
	plugins := DeepLinkPlugins(ctx)
	if len(plugins) != 1 || string(plugins[0].Data) != string(claims.Data) {
		t.Fatalf("plugins: %+v", plugins)
	}
	err = Switch(ctx, types.CoreCallHeader{Fn: Update}, []types.DeserializedData{
		{Type: types.NUMBER, Data: float64(9)},
		{Type: types.OBJECT, Data: claims},
	}, &response)
	if err == nil {
		t.Fatal("updated a plugin that isn't there")
	}
}
