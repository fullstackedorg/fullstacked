package plugin

import (
	"fmt"
	"fullstackedorg/fullstacked/types"
	"time"
)

// A deeplink can reach a context before its project registered a deeplink
// plugin (the deeplink that launched the app): it waits for the next deeplink
// plugin to be ready, at most maxPendingDeepLinks per context and for
// pendingDeepLinkTTL, so nothing piles up if no plugin ever registers.
const (
	maxPendingDeepLinks = 8
	pendingDeepLinkTTL  = 60 * time.Second
)

var now = time.Now

// TriggerDeepLink calls the deeplink plugins of ctx with url and returns how
// many were called, or queues url when none is registered yet. The calls run
// in goroutines: platforms call DeepLink synchronously, often from the thread
// that also delivers the plugin stream events to the JS runtime, so waiting
// here would deadlock.
func TriggerDeepLink(ctx *types.Context, url string) int {
	plugins := GetPluginsOfTypes(ctx, types.PluginTypeDeepLink)
	if len(plugins) == 0 {
		queueDeepLink(ctx, url)
		return 0
	}
	for _, p := range plugins {
		go callDeepLink(ctx, p.Id, url)
	}
	return len(plugins)
}

// deliverPendingDeepLinks hands the queued deeplinks to a deeplink plugin that
// just became ready, in the order they came: one goroutine each raced, and
// the plugin could get them in any order.
func deliverPendingDeepLinks(ctx *types.Context, pluginId uint8) {
	urls := takePendingDeepLinks(ctx)
	if len(urls) == 0 {
		return
	}
	go func() {
		for _, url := range urls {
			callDeepLink(ctx, pluginId, url)
		}
	}()
}

func callDeepLink(ctx *types.Context, pluginId uint8, url string) {
	_, err := Call(ctx, pluginId, []types.SerializableData{url})
	if err != nil {
		fmt.Println("deeplink plugin error:", err.Error())
	}
}

func queueDeepLink(ctx *types.Context, url string) {
	ctx.PendingDeepLinksMutex.Lock()
	pending := append(unexpiredDeepLinks(ctx.PendingDeepLinks), types.PendingDeepLink{
		Url:        url,
		ReceivedAt: now(),
	})
	if len(pending) > maxPendingDeepLinks {
		pending = pending[len(pending)-maxPendingDeepLinks:]
	}
	ctx.PendingDeepLinks = pending
	ctx.PendingDeepLinksMutex.Unlock()

	// free the memory even if no deeplink plugin ever registers
	time.AfterFunc(pendingDeepLinkTTL, func() {
		prunePendingDeepLinks(ctx)
	})
}

func takePendingDeepLinks(ctx *types.Context) []string {
	ctx.PendingDeepLinksMutex.Lock()
	defer ctx.PendingDeepLinksMutex.Unlock()

	urls := []string{}
	for _, pending := range unexpiredDeepLinks(ctx.PendingDeepLinks) {
		urls = append(urls, pending.Url)
	}
	ctx.PendingDeepLinks = nil
	return urls
}

func prunePendingDeepLinks(ctx *types.Context) {
	ctx.PendingDeepLinksMutex.Lock()
	defer ctx.PendingDeepLinksMutex.Unlock()

	ctx.PendingDeepLinks = unexpiredDeepLinks(ctx.PendingDeepLinks)
	if len(ctx.PendingDeepLinks) == 0 {
		ctx.PendingDeepLinks = nil
	}
}

func unexpiredDeepLinks(pending []types.PendingDeepLink) []types.PendingDeepLink {
	cutoff := now().Add(-pendingDeepLinkTTL)
	kept := []types.PendingDeepLink{}
	for _, p := range pending {
		if p.ReceivedAt.After(cutoff) {
			kept = append(kept, p)
		}
	}
	return kept
}

// DeepLinkPlugin is what routing reads of a deeplink plugin of a context:
// the data it registered with (its claims, see package links)
type DeepLinkPlugin struct {
	Id   uint8
	Data []byte
}

// DeepLinkPlugins are the deeplink plugins of ctx, their data copied
func DeepLinkPlugins(ctx *types.Context) []DeepLinkPlugin {
	ensurePlugins(ctx)
	ctx.PluginsMutex.Lock()
	defer ctx.PluginsMutex.Unlock()
	var plugins []DeepLinkPlugin
	for _, p := range ctx.Plugins {
		if p.Type == types.PluginTypeDeepLink {
			plugins = append(plugins, DeepLinkPlugin{Id: p.Id, Data: append([]byte(nil), p.Data.Data...)})
		}
	}
	return plugins
}

// the plugin calls of DeliverDeepLink (Call, replaced in tests)
var callPlugin = Call

// DeliverDeepLink offers url to every deeplink plugin of ctx and tells
// whether one handled it: they are called with url and true (offered: they
// may decline), where a link that is theirs (TriggerDeepLink: the one that
// opened their window, or one their parent sent) comes alone. A handler that
// returns false declines, anything else handles it (handlers written before
// routing return nothing). A plugin that fails or doesn't answer within
// timeout declines; its late answer is ignored. With no deeplink plugin, it
// declines at once.
func DeliverDeepLink(ctx *types.Context, url string, timeout time.Duration) bool {
	plugins := DeepLinkPlugins(ctx)
	if len(plugins) == 0 {
		return false
	}
	answers := make(chan bool, len(plugins))
	for _, p := range plugins {
		go func(id uint8) {
			response, err := callPlugin(ctx, id, []types.SerializableData{url, true})
			if err != nil {
				fmt.Println("deeplink plugin error:", err.Error())
				answers <- false
				return
			}
			declined := len(response) > 0 && response[0].Type == types.BOOLEAN && !response[0].Data.(bool)
			answers <- !declined
		}(p.Id)
	}
	deadline := time.After(timeout)
	for range plugins {
		select {
		case handled := <-answers:
			if handled {
				return true
			}
		case <-deadline:
			return false
		}
	}
	return false
}
