package pins

import (
	"errors"
	"net/url"
	"path"
	"strings"
)

// The two kinds of open link: open builds the project and runs it
// (`fullstacked -l <link> <project>`), run runs what is built already
// (`run -l <link> <project>`, a release that ships no sources)
const (
	ActionOpen = "open"
	ActionRun  = "run"
)

// OpenLink is a parsed fullstacked://open/<project>?<params> or
// fullstacked://run/<project>?<params> link
type OpenLink struct {
	// ActionOpen or ActionRun
	Action string `json:"action"`
	// the project's directory, relative to the projects root (the root the
	// host starts with): "demo", "cloud/workspace/demo"
	Project string `json:"project"`
	// the query, without its "?"
	Query string `json:"query"`
}

var errNotOpenLink = errors.New("not a fullstacked://open/<project> or fullstacked://run/<project> link")

// linkAction is the action a link starts with ("open/…", "run/…"), "" for
// any other
func linkAction(rest string) string {
	for _, action := range []string{ActionOpen, ActionRun} {
		if strings.HasPrefix(rest, action+"/") {
			return action
		}
	}
	return ""
}

// IsOpenLink tells an open link (fullstacked://open/…, fullstacked:///run/…,
// fullstacked:open/…) from any other link, valid or not
func IsOpenLink(link string) bool {
	rest, ok := strings.CutPrefix(link, "fullstacked:")
	if !ok {
		return false
	}
	return linkAction(strings.TrimLeft(rest, "/")) != ""
}

// ParseOpenLink reads fullstacked://open/<project>?<params>, also written
// fullstacked:///open/… or fullstacked:open/…, and the same with run/
// instead of open/. <project> is a directory under
// the projects root, URL-encoded, its segments separated by / (or %2F). A
// project that climbs out (..), an absolute path, a drive or backslashes are
// refused. Same rules as parseOpenLink in the runtime lib (pin/link.ts).
func ParseOpenLink(link string) (OpenLink, error) {
	rest := link
	switch {
	case strings.HasPrefix(rest, "fullstacked://"):
		rest = rest[len("fullstacked://"):]
	case strings.HasPrefix(rest, "fullstacked:"):
		rest = rest[len("fullstacked:"):]
	default:
		return OpenLink{}, errNotOpenLink
	}
	rest = strings.TrimPrefix(rest, "/")
	action := linkAction(rest)
	if action == "" {
		return OpenLink{}, errNotOpenLink
	}
	rest = rest[len(action)+1:]

	if i := strings.IndexByte(rest, '#'); i >= 0 {
		rest = rest[:i]
	}
	query := ""
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		query = rest[i+1:]
		rest = rest[:i]
	}

	project, err := url.PathUnescape(rest)
	if err != nil {
		return OpenLink{}, errors.New("the project in the link is not URL-encoded correctly")
	}
	project, err = CleanProject(project)
	if err != nil {
		return OpenLink{}, err
	}
	return OpenLink{Action: action, Project: project, Query: query}, nil
}

// CleanProject checks a project directory relative to the projects root and
// returns it cleaned ("demo/", "./demo" -> "demo")
func CleanProject(project string) (string, error) {
	if project == "" {
		return "", errors.New("the link names no project")
	}
	if strings.ContainsAny(project, "\\\x00") || strings.HasPrefix(project, "/") ||
		(len(project) > 1 && project[1] == ':') {
		return "", errors.New("the project must be a directory under the projects root, not " + project)
	}
	for _, segment := range strings.Split(project, "/") {
		if segment == ".." {
			return "", errors.New("the project must be a directory under the projects root, not " + project)
		}
	}
	cleaned := path.Clean(project)
	if cleaned == "." || cleaned == "" {
		return "", errors.New("the link names no project")
	}
	return cleaned, nil
}

// LinkFor is the link of project with query for action (ActionOpen,
// ActionRun), encoded segment by segment
func LinkFor(action string, project string, query string) string {
	segments := strings.Split(project, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	link := "fullstacked:///" + action + "/" + strings.Join(segments, "/")
	if query != "" {
		link += "?" + query
	}
	return link
}
