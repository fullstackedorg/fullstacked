package git

import (
	"errors"
	"fullstackedorg/fullstacked/types"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// The CLI's saved credentials, one https://user:password@host per line like
// git's own store. A project never gets them: it registers a git-auth plugin.

var credentialsMutex sync.Mutex

func credentialsFile() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "fullstacked", "git-credentials"), err
}

func readCredentials() ([]*url.URL, error) {
	file, err := credentialsFile()
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	saved := []*url.URL{}
	for line := range strings.Lines(string(content)) {
		if u, err := url.Parse(strings.TrimSpace(line)); err == nil && u.User != nil {
			saved = append(saved, u)
		}
	}
	return saved, err
}

func savedCredentials(host string) (*types.GitAuth, error) {
	credentialsMutex.Lock()
	defer credentialsMutex.Unlock()
	saved, err := readCredentials()
	for _, u := range saved {
		if u.Host == host {
			password, _ := u.User.Password()
			return &types.GitAuth{Username: u.User.Username(), Password: password}, nil
		}
	}
	return nil, err
}

// setCredentials is who the CLI is for a host: for this run, and the next ones
// with save. Without a username, the host is forgotten.
func setCredentials(ctx *types.Context, host string, auth types.GitAuth, save bool) error {
	if !ctx.Host {
		return errors.New("a project has no credentials of its own: register a git-auth plugin")
	}
	if ctx.GitAuthsMutex == nil {
		ctx.GitAuthsMutex = &sync.Mutex{}
	}
	ctx.GitAuthsMutex.Lock()
	if ctx.GitAuths == nil {
		ctx.GitAuths = map[string]*types.GitAuth{}
	}
	if auth.Username == "" {
		delete(ctx.GitAuths, host)
	} else {
		ctx.GitAuths[host] = &auth
	}
	ctx.GitAuthsMutex.Unlock()
	if !save {
		return nil
	}

	credentialsMutex.Lock()
	defer credentialsMutex.Unlock()
	saved, err := readCredentials()
	if err != nil {
		return err
	}
	saved = slices.DeleteFunc(saved, func(u *url.URL) bool { return u.Host == host })
	if auth.Username != "" {
		saved = append(saved, &url.URL{Scheme: "https", Host: host, User: url.UserPassword(auth.Username, auth.Password)})
	}
	content := strings.Builder{}
	for _, u := range saved {
		content.WriteString(u.String() + "\n")
	}

	file, err := credentialsFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	// a new file for its mode: only the user reads it
	next, err := os.CreateTemp(filepath.Dir(file), "git-credentials-*")
	if err != nil {
		return err
	}
	_, err = next.WriteString(content.String())
	if err = errors.Join(err, next.Close()); err == nil {
		err = os.Rename(next.Name(), file)
	}
	if err != nil {
		os.Remove(next.Name())
	}
	return err
}
