// Package links sends a fullstacked: link from the OS to one main context:
// a window the host opened for itself (the shell, or the project of
// initialDirectory), never a project it ran. A project gets a link only from
// its parent, with plugin.deeplink(url, ctx), under the parent's root.
//
// A main context says which links it takes with the claims of its deeplink
// plugins (registered with the plugin, see Claims): the links it prefers,
// then the ones it allows. The core picks, among the main contexts whose root
// holds the link's project:
//
//  1. one that prefers the link, the most specific claim first
//  2. one that allows it
//  3. a window still loading, or one whose plugins declare no claims
//
// and among equals, the window focused last. The chosen context's handler
// answers: false declines, and the next one gets the link; with none left,
// the host opens a new main window for it. A link the same as one just
// opened is dropped (a double tap, a link delivered twice).
//
// This is how UIKit scenes (activation conditions), SwiftUI
// (handlesExternalEvents) and Windows app instances (FindOrRegisterForKey)
// pick a window, with the rule of the sandbox on top: a context only gets
// the links of the projects in its root.
package links

import (
	"encoding/json"
	"fmt"
	"fullstackedorg/fullstacked/internal/pins"
	"fullstackedorg/fullstacked/internal/plugin"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Claim is a link a context takes. Every field it sets must match: the
// link's action (open, run, command…, its first segment), its project (open
// and run links) and each param, the value compared without case. A param
// claimed as "" matches a link without it. An empty claim matches any link.
type Claim struct {
	Action  string            `json:"action,omitempty"`
	Project string            `json:"project,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
}

// Claims are what a deeplink plugin registers with, under "claims" in its
// data: plugin.register("deeplink", { data: { claims }, callback })
type Claims struct {
	Prefers []Claim `json:"prefers,omitempty"`
	Allows  []Claim `json:"allows,omitempty"`
}

// Link is a fullstacked: link as routing reads it
type Link struct {
	Action string
	// open and run links: the project, cleaned ("" for another link, or an
	// open link whose project is refused)
	Project string
	Params  url.Values
}

// Parse reads a fullstacked: link; false for anything else
func Parse(raw string) (Link, bool) {
	rest, ok := strings.CutPrefix(raw, "fullstacked:")
	if !ok {
		return Link{}, false
	}
	if parsed, err := pins.ParseOpenLink(raw); err == nil {
		params, _ := url.ParseQuery(parsed.Query)
		return Link{Action: parsed.Action, Project: parsed.Project, Params: params}, true
	}
	rest = strings.TrimLeft(rest, "/")
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		rest = rest[:i]
	}
	link := Link{Action: rest}
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		link.Action = rest[:i]
	}
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		link.Params, _ = url.ParseQuery(rest[i+1:])
	}
	return link, true
}

// specificity of the claim for the link (how many fields it sets), -1 when
// it doesn't match
func (c Claim) match(link Link) int {
	score := 0
	if c.Action != "" {
		if !strings.EqualFold(c.Action, link.Action) {
			return -1
		}
		score++
	}
	if c.Project != "" {
		project, err := pins.CleanProject(c.Project)
		if err != nil || link.Project == "" || project != link.Project {
			return -1
		}
		score++
	}
	for name, value := range c.Params {
		if !strings.EqualFold(link.Params.Get(name), value) {
			return -1
		}
		score++
	}
	return score
}

// best is the highest specificity among claims for link, -1 for none
func best(claims []Claim, link Link) int {
	score := -1
	for _, c := range claims {
		if s := c.match(link); s > score {
			score = s
		}
	}
	return score
}

// claimFor is the claim a link makes for the window that took it while
// loading: the same action, project and params
func claimFor(link Link) Claim {
	c := Claim{Action: link.Action, Project: link.Project, Params: map[string]string{}}
	for name := range link.Params {
		c.Params[name] = link.Params.Get(name)
	}
	return c
}

// inScope: the link's project is in the context's root (links without a
// project: every main context)
func inScope(ctx *types.Context, link Link) bool {
	if link.Project == "" {
		return true
	}
	project := filepath.Join(store.HostRoot, filepath.FromSlash(link.Project))
	rel, err := filepath.Rel(filepath.Clean(ctx.Directories.Root), project)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

const (
	// a context that prefers the link, then allows it, then takes any
	rankPrefers = 3
	rankAllows  = 2
	rankAny     = 1
)

type candidate struct {
	ctx       *types.Context
	rank      int
	score     int
	focusedAt int64
	// no deeplink plugin yet: the link waits for one (no answer)
	queue bool
}

// a window keeps the link it took while loading as a claim this long, the
// time for its page to register its own
var provisionalTTL = 60 * time.Second

func rankOf(ctx *types.Context, link Link) (candidate, bool) {
	state := store.HostStateOf(ctx, provisionalTTL)
	c := candidate{ctx: ctx, focusedAt: state.FocusedAt}

	// the best (rank, specificity) any of its deeplink plugins gives
	declared := false
	keep := func(rank int, score int) {
		if score >= 0 && (rank > c.rank || (rank == c.rank && score > c.score)) {
			c.rank, c.score = rank, score
		}
	}
	for _, p := range plugin.DeepLinkPlugins(ctx) {
		var data struct {
			Claims *Claims `json:"claims"`
		}
		if json.Unmarshal(p.Data, &data) != nil || data.Claims == nil {
			// registered before claims existed: takes any link, last
			keep(rankAny, 0)
			continue
		}
		declared = true
		keep(rankPrefers, best(data.Claims.Prefers, link))
		keep(rankAllows, best(data.Claims.Allows, link))
	}
	if c.rank > 0 {
		return c, true
	}
	if declared {
		return c, false
	}

	// no deeplink plugin (yet): the link waits for one
	c.queue = true
	if state.ProvisionalLink != "" {
		if taken, ok := Parse(state.ProvisionalLink); ok {
			if s := claimFor(taken).match(link); s >= 0 {
				c.rank, c.score = rankPrefers, s
				return c, true
			}
		}
	}
	if state.Loading {
		c.rank, c.score = rankAny, 0
		return c, true
	}
	return c, false
}

// Choose orders the main contexts that may take the link, best first
func Choose(link Link) []candidate {
	var candidates []candidate
	for _, ctx := range store.HostContexts() {
		if !inScope(ctx, link) {
			continue
		}
		if c, ok := rankOf(ctx, link); ok {
			candidates = append(candidates, c)
		}
	}
	order(candidates)
	return candidates
}

// order sorts candidates best first: rank, specificity, the window focused
// last, then the oldest context
func order(candidates []candidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.rank != b.rank {
			return a.rank > b.rank
		}
		if a.score != b.score {
			return a.score > b.score
		}
		if a.focusedAt != b.focusedAt {
			return a.focusedAt > b.focusedAt
		}
		return a.ctx.Id < b.ctx.Id
	})
}

// Resume hands an open link to one of a project's running contexts (its pin
// tapped while it runs), picked by their claims as Open picks a main
// context, each declining in turn. It answers the context that took the
// link, or that keeps it for its first deeplink plugin when none is
// registered yet, else -1: every one declined (FullStacked Cloud's window of
// another sign-in authority), and the caller starts the project again for
// the link, in a window of its own.
func Resume(raw string, ctxs []*types.Context) int {
	link, ok := Parse(raw)
	if !ok || len(ctxs) == 0 {
		return -1
	}
	var candidates []candidate
	var waiting *types.Context
	for _, ctx := range ctxs {
		if c, ok := rankOf(ctx, link); ok {
			candidates = append(candidates, c)
		} else if c.queue && waiting == nil {
			waiting = ctx
		}
	}
	order(candidates)
	for _, c := range candidates {
		if c.queue {
			queueDeepLink(c.ctx, raw)
			return int(c.ctx.Id)
		}
		if deliverDeepLink(c.ctx, raw, answerTimeout) {
			return int(c.ctx.Id)
		}
	}
	if len(candidates) == 0 && waiting != nil {
		// a project without a deeplink plugin yet: the first it registers
		queueDeepLink(waiting, raw)
		return int(waiting.Id)
	}
	return -1
}

// how long a handler has to answer before the next context gets the link
var answerTimeout = 5 * time.Second

// a link the same as one opened this recently is dropped
var duplicateWindow = 2 * time.Second

var (
	recentMutex sync.Mutex
	recent      = map[string]time.Time{}
)

func duplicate(raw string) bool {
	recentMutex.Lock()
	defer recentMutex.Unlock()
	now := time.Now()
	for link, at := range recent {
		if now.Sub(at) >= duplicateWindow {
			delete(recent, link)
		}
	}
	if _, seen := recent[raw]; seen {
		return true
	}
	recent[raw] = now
	return false
}

// OnOpenWindow asks the host to open a main window for a link every context
// declined (set by the host's setOnOpenWindow): the host does what it does
// when Open answers -1
var OnOpenWindow = func(link string) {
	fmt.Println("links: no context took", link)
}

// Open routes a link from the OS. It answers -1 when no main context may
// take it: the host opens a main window and sends it the link (DeepLink,
// which the new window takes, see store.TakeLink). Otherwise it answers 0
// and the chosen context's handler gets the link; if every one declines,
// OnOpenWindow.
func Open(raw string) int {
	link, ok := Parse(raw)
	if !ok {
		return 0
	}
	if duplicate(raw) {
		return 0
	}
	candidates := Choose(link)
	if len(candidates) == 0 {
		return -1
	}
	go deliver(raw, candidates)
	return 0
}

// the deliveries (package plugin, replaced in tests)
var (
	deliverDeepLink = plugin.DeliverDeepLink
	queueDeepLink   = func(ctx *types.Context, link string) { plugin.TriggerDeepLink(ctx, link) }
)

func deliver(raw string, candidates []candidate) {
	for _, c := range candidates {
		if c.queue {
			// a window still loading takes it once; one that took a link
			// like it gets this one too
			state := store.HostStateOf(c.ctx, provisionalTTL)
			if store.TakeLink(c.ctx, raw) || state.ProvisionalLink != "" {
				queueDeepLink(c.ctx, raw)
				return
			}
			continue
		}
		if deliverDeepLink(c.ctx, raw, answerTimeout) {
			return
		}
	}
	OnOpenWindow(raw)
}
