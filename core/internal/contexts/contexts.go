// Package contexts is the Contexts module: the running contexts a context
// sees (its root and the directories under it), and what it can do to them.
// See store/registry.go and docs/api/contexts.md.
package contexts

import (
	"errors"
	"fullstackedorg/fullstacked/internal/logs"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
)

type ContextsFn = uint8

const (
	// the running contexts in the caller's root or under it
	List ContextsFn = 0
	// the running contexts of a directory (not in safe mode)
	Find ContextsFn = 1
	// close a context (id, serial?, recursive?)
	Close ContextsFn = 2
	// reload a context's page in place (id, serial?, styles?), or only its
	// stylesheets
	Reload ContextsFn = 3
	// the page's control stream: "exit", "reload" and "styles" events
	Watch ContextsFn = 4
	// one context (id, serial?), to check it before focusing its window
	Get ContextsFn = 5
	// the page's own logs (a batch, in JSON)
	WriteLogs ContextsFn = 6
	// the logs a context kept (id, serial?, after?, level?); it keeps them
	// from the first time they are asked for
	ReadLogs ContextsFn = 7
	// the same, then the ones that come: "entries" events
	WatchLogs ContextsFn = 8
)

func number(data []types.DeserializedData, i int) (float64, bool) {
	if len(data) > i && data[i].Type == types.NUMBER {
		return data[i].Data.(float64), true
	}
	return 0, false
}

func target(ctx *types.Context, data []types.DeserializedData) (*types.Context, error) {
	id, ok := number(data, 0)
	if !ok || id < 0 || id > 255 || id != float64(uint8(id)) {
		return nil, errors.New("a context id (0 to 255) is required")
	}
	serial, _ := number(data, 1)
	return store.ContextFor(ctx, uint8(id), uint64(serial))
}

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	switch header.Fn {
	case List:
		response.Type = types.CoreResponseData
		response.Data = store.ListContexts(ctx)
		return nil
	case Find:
		if len(data) == 0 || data[0].Type != types.STRING {
			return errors.New("find requires a directory")
		}
		found, err := store.FindContexts(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		response.Data = found
		return nil
	case Get:
		t, err := target(ctx, data)
		if err != nil {
			return err
		}
		for _, info := range store.ListContexts(ctx) {
			if info.Id == t.Id {
				response.Type = types.CoreResponseData
				response.Data = info
				return nil
			}
		}
		return errors.New("no running context")
	case Close:
		t, err := target(ctx, data)
		if err != nil {
			return err
		}
		recursive := len(data) > 2 && data[2].Type == types.BOOLEAN && data[2].Data.(bool)
		store.CloseContext(types.ContextRef{Id: t.Id, Serial: t.Serial}, recursive)
		response.Type = types.CoreResponseData
		return nil
	case Reload:
		t, err := target(ctx, data)
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		if len(data) > 2 && data[2].Type == types.BOOLEAN && data[2].Data.(bool) {
			return store.ReloadStyles(t)
		}
		return store.ReloadContext(t)
	case WriteLogs:
		if len(data) == 0 || data[0].Type != types.STRING {
			return errors.New("logs are a batch of entries")
		}
		response.Type = types.CoreResponseData
		return logs.Write(ctx, []byte(data[0].Data.(string)))
	case ReadLogs, WatchLogs:
		t, err := target(ctx, data)
		if err != nil {
			return err
		}
		after, _ := number(data, 2)
		level := ""
		if len(data) > 3 && data[3].Type == types.STRING {
			level = data[3].Data.(string)
		}
		wanted, err := logs.NewFilter(uint64(after), level)
		if err != nil {
			return err
		}
		kept := store.KeepLogs(t, nil)
		if header.Fn == ReadLogs {
			response.Type = types.CoreResponseData
			response.Data = logs.Read(kept, wanted)
			return nil
		}
		response.Type = types.CoreResponseStream
		response.Stream = logs.Stream(kept, wanted)
		return nil
	case Watch:
		response.Type = types.CoreResponseStream
		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				store.OpenControlStream(ctx, streamId)
			},
			Close: func(ctx *types.Context, streamId uint32) {
				store.CloseControlStream(ctx, streamId)
			},
		}
		return nil
	}

	return errors.New("unknown contexts function")
}
