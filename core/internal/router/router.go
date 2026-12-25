package router

import (
	"encoding/json"
	"errors"
	"fullstackedorg/fullstacked/internal/agents"
	"fullstackedorg/fullstacked/internal/bundle"
	"fullstackedorg/fullstacked/internal/config"
	"fullstackedorg/fullstacked/internal/contexts"
	"fullstackedorg/fullstacked/internal/crypto"
	"fullstackedorg/fullstacked/internal/dgram"
	"fullstackedorg/fullstacked/internal/dns"
	"fullstackedorg/fullstacked/internal/fetch"
	"fullstackedorg/fullstacked/internal/frames"
	"fullstackedorg/fullstacked/internal/fs"
	"fullstackedorg/fullstacked/internal/git"
	"fullstackedorg/fullstacked/internal/links"
	"fullstackedorg/fullstacked/internal/logs"
	"fullstackedorg/fullstacked/internal/net"
	"fullstackedorg/fullstacked/internal/os"
	"fullstackedorg/fullstacked/internal/packages"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/internal/pins"
	"fullstackedorg/fullstacked/internal/plugin"
	"fullstackedorg/fullstacked/internal/serialization"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/internal/stream"
	"fullstackedorg/fullstacked/internal/test"
	"fullstackedorg/fullstacked/internal/tunnel"
	"fullstackedorg/fullstacked/internal/typescript"
	"fullstackedorg/fullstacked/internal/websocket"
	"fullstackedorg/fullstacked/internal/zlib"
	"fullstackedorg/fullstacked/types"
	stdos "os"
	"path/filepath"
	"strconv"
	"strings"
)

type CoreFn = uint8

const (
	StaticFile CoreFn = 0
	Run        CoreFn = 1
	Cwd        CoreFn = 2
	Chdir      CoreFn = 3
	GetEnv     CoreFn = 4
	Exit       CoreFn = 5
	DeepLink   CoreFn = 6
	Version    CoreFn = 7
	// Focused: the host says the caller's window got the focus (links
	// between windows that claim a link go to the one focused last)
	Focused CoreFn = 8
)

/*
0: 1 byte ctx
1: 1 byte id
2: 1 byte module
3: 1 byte fn
4: 1 byte (0 = async, 1 sync)
5: n bytes data
*/

// Every call names its caller: the context of the page (or worker) it came
// from, which the host knows, never what the page writes. A payload whose
// context byte names another context is refused, a page would act with that
// context's root otherwise (the shell's is every project). The host's own
// calls (a deeplink to each window) name the context they go to.

func Call(caller uint8, payload []byte) (int, error) {
	ctx, header, data, err := parseCall(caller, payload)
	if err != nil {
		return 0, err
	}

	ctx.ResponsesMutex.Lock()
	_, used := ctx.Responses[header.Id]
	ctx.ResponsesMutex.Unlock()

	if used {
		return 0, errors.New("id already in use for another call")
	}

	return store.StoreResponse(ctx, header, processCall(ctx, header, data))
}

// CallWithResponse processes the call and returns its response payload
// directly, the request id is not used so concurrent calls never collide
func CallWithResponse(caller uint8, payload []byte) ([]byte, error) {
	ctx, header, data, err := parseCall(caller, payload)
	if err != nil {
		return nil, err
	}

	return store.BuildResponse(ctx, processCall(ctx, header, data))
}

// Responses from this size go on the frame stream when the call came on a
// message channel: messages carry strings (base64) the page then decodes,
// frames carry bytes.
const ResponseFrameMinSize = 16 << 10

// CallForMessage processes a call received on a message channel. A large
// response is queued as a response frame when a frame reader is attached,
// then framed is true and the message reply carries nothing. Errors come
// back as error responses so a reply is only empty when framed.
func CallForMessage(caller uint8, payload []byte) (response []byte, framed bool) {
	ctx, header, data, err := parseCall(caller, payload)
	if err == nil {
		response, err = store.BuildResponse(ctx, processCall(ctx, header, data))
	}
	if err != nil {
		response, _ = store.BuildResponse(nil, types.CoreCallResponse{
			Type: types.CoreResponseError,
			Data: err.Error(),
		})
		return response, false
	}

	if len(response) >= ResponseFrameMinSize && ctx.Frames.Push(uint32(header.Id), frames.FlagResponse, response) {
		return nil, true
	}

	return response, false
}

func parseCall(caller uint8, payload []byte) (*types.Context, types.CoreCallHeader, []types.DeserializedData, error) {
	header := types.CoreCallHeader{}

	if len(payload) < 5 {
		return nil, header, nil, errors.New("payload needs at least ctx, id, module, function, sync/async")
	}

	ctxId := payload[0]
	if ctxId != caller {
		return nil, header, nil, errors.New("a call runs in its caller's context " + strconv.Itoa(int(caller)) + ", not " + strconv.Itoa(int(ctxId)))
	}
	ctx, ok := store.GetContext(ctxId)

	if !ok {
		return nil, header, nil, errors.New("unkown call context " + strconv.Itoa(int(ctxId)))
	}

	header = types.CoreCallHeader{
		Id:     payload[1],
		Module: payload[2],
		Fn:     payload[3],
		Sync:   payload[4],
	}

	data, err := serialization.DeserializeAll(payload[5:])

	if err != nil {
		return nil, header, nil, errors.New("failed to deserialize payload data")
	}

	return ctx, header, data, nil
}

func processCall(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
) types.CoreCallResponse {
	response := types.CoreCallResponse{}

	coreError := callProcess(ctx, header, data, &response)

	if coreError != nil {
		return types.CoreCallResponse{
			Type: types.CoreResponseError,
			Data: coreError.Error(),
		}
	}

	return response
}

var modules = map[types.CoreModule]types.ModuleSwitch{
	types.Core:       Switch,
	types.Stream:     stream.Switch,
	types.Path:       path.Switch,
	types.Fs:         fs.Switch,
	types.Os:         os.Switch,
	types.Fetch:      fetch.Switch,
	types.Bundle:     bundle.Switch,
	types.Net:        net.Switch,
	types.Tunnel:     tunnel.Switch,
	types.Dns:        dns.Switch,
	types.Git:        git.Switch,
	types.Packages:   packages.Switch,
	types.Dgram:      dgram.Switch,
	types.Test:       test.Switch,
	types.Plugin:     plugin.Switch,
	types.WebSocket:  websocket.Switch,
	types.Config:     config.Switch,
	types.Crypto:     crypto.Switch,
	types.Zlib:       zlib.Switch,
	types.Contexts:   contexts.Switch,
	types.Pins:       pins.Switch,
	types.Agents:     agents.Switch,
	types.Typescript: typescript.Switch,
}

func callProcess(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	moduleSwitch, ok := modules[header.Module]

	if !ok {
		return errors.New("unknown module")
	}

	return moduleSwitch(ctx, header, data, response)
}

var OnNewContext = func(ctx uint8) {}

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	switch header.Fn {
	case StaticFile:
		response.Type = types.CoreResponseData
		response.Data = staticFile(ctx, data[0].Data.(string))
		return nil
	case Run:
		response.Type = types.CoreResponseData
		// a context only starts contexts in its own root or a directory under it
		directory, _ := data[0].Data.(string)
		root, ok := path.JoinUnderRoot(ctx.Directories.Root, directory)
		if !ok {
			return errors.New("run: " + directory + " is outside the context's root")
		}

		safe := false
		if len(data) > 2 && data[2].Type == types.BOOLEAN {
			safe = data[2].Data.(bool)
		}

		// recorded as a child of the caller (store/registry.go)
		id, err := store.NewChildContext(ctx, root, safe)
		if err != nil {
			return err
		}
		response.Data = id

		// transform mode: the page is served from the sources (bundle/transform.go).
		// A project without sources (shipped pre-built) runs from out/.
		if len(data) > 3 && data[3].Type == types.STRING && data[3].Data.(string) == "transform" {
			if newCtx, ok := store.GetContext(id); ok {
				if _, _, err := bundle.TransformRoot(newCtx.Directories.Root); err == nil {
					newCtx.Transform = true
					bundle.RunTransform(ctx, newCtx.Directories.Root)
				}
			}
		}

		// the page's logs are kept from its start (package logs), also in the
		// file named, in the caller's root
		if len(data) > 4 && data[4].Type == types.STRING {
			newCtx, ok := store.GetContext(id)
			if !ok {
				return errors.New("run: the context ended")
			}
			var file *stdos.File
			if name := data[4].Data.(string); name != "" {
				if file, err = logs.OpenFile(ctx, name); err != nil {
					store.CloseContext(types.ContextRef{Id: id, Serial: newCtx.Serial}, false)
					return err
				}
			}
			store.KeepLogs(newCtx, file)
		}

		if len(data) > 1 && data[1].Type == types.OBJECT {
			env := (map[string]string)(nil)
			err := json.Unmarshal(data[1].Data.(types.DeserializedRawObject).Data, &env)

			if err == nil {
				store.SetEnvironmentData(id, env)
			}
		}

		return nil
	case Cwd:
		response.Type = types.CoreResponseData
		response.Data = ctx.Cwd
		return nil
	case Chdir:
		response.Type = types.CoreResponseData
		dir := data[0].Data.(string)
		if dir == "" {
			dir = "/"
		}

		currentCwd := ctx.Cwd
		if currentCwd == "" {
			currentCwd = "/"
		}

		isAbs := filepath.IsAbs(dir) || strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, "\\")
		var targetCwd string
		if isAbs {
			targetCwd = dir
		} else {
			targetCwd = filepath.Join(currentCwd, dir)
		}

		targetCwd = filepath.Clean(targetCwd)
		if !strings.HasPrefix(targetCwd, "/") && !strings.HasPrefix(targetCwd, "\\") {
			targetCwd = "/" + targetCwd
		}
		targetCwd = filepath.ToSlash(targetCwd)

		if targetCwd == "" || targetCwd == "." {
			targetCwd = "/"
		}

		ctx.Cwd = targetCwd
		return nil
	case GetEnv:
		response.Type = types.CoreResponseData
		response.Data = ctx.Env
		return nil
	case Version:
		response.Type = types.CoreResponseData
		response.Data = bundle.FullStackedVersion()
		return nil
	case Focused:
		store.Focused(ctx)
		response.Type = types.CoreResponseData
		response.Data = nil
		return nil
	case Exit:
		response.Type = types.CoreResponseData
		// exit --all: the contexts it ran close with it, else they keep running
		closeChildren := len(data) > 0 && data[0].Type == types.BOOLEAN && data[0].Data.(bool)
		store.ExitContext(ctx.Id, closeChildren)
		return nil
	case DeepLink:
		if len(data) == 0 || data[0].Type != types.STRING {
			return errors.New("deeplink requires a url string")
		}
		response.Type = types.CoreResponseData
		url := data[0].Data.(string)
		// An open link from the OS (a pin opened; a host sends it to every
		// context) opens a main context of its own: a new shell window, or
		// the project of initialDirectory (the cloud client), which starts or
		// resumes the project and hands it the link with a direct call
		// (plugin.deeplink in the lib, which passes true and the project's
		// context). Only the window the host just opened for it takes it (see
		// store.TakeOpenLink), the others answer -1: with no taker, the host
		// starts a main context, as at launch, and sends it the link.
		direct := len(data) > 1 && data[1].Type == types.BOOLEAN && data[1].Data.(bool)
		if direct && len(data) > 2 && data[2].Type == types.STRING {
			// a project's running contexts (its directory, in the caller's
			// root), the one its claims pick first: its id, -1 when every one
			// declined (pin.resume in the lib)
			found, err := store.FindContexts(ctx, data[2].Data.(string))
			if err != nil {
				return err
			}
			running := []*types.Context{}
			for _, info := range found {
				if c, err := store.ContextFor(ctx, info.Id, info.Serial); err == nil {
					running = append(running, c)
				}
			}
			response.Data = float64(links.Resume(url, running))
			return nil
		}
		if direct {
			// to the caller itself, or a context in its root or under it,
			// the rule of contexts close, reload and focus
			target := ctx
			if len(data) > 2 && data[2].Type == types.NUMBER {
				id := data[2].Data.(float64)
				if id < 0 || id > 255 || id != float64(uint8(id)) {
					return errors.New("a context id (0 to 255) is required")
				}
				t, err := store.ContextFor(ctx, uint8(id), 0)
				if err != nil {
					return err
				}
				target = t
			}
			response.Data = float64(plugin.TriggerDeepLink(target, url))
			return nil
		}
		if pins.IsOpenLink(url) && !store.TakeLink(ctx, url) {
			// numbers, not ints (an object): hosts read them
			response.Data = float64(-1)
			return nil
		}
		response.Data = float64(plugin.TriggerDeepLink(ctx, url))
		return nil
	}

	return errors.New("unknown core function")
}
