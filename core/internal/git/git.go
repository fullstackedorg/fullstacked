package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"fullstackedorg/fullstacked/internal/fs"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/internal/plugin"
	"fullstackedorg/fullstacked/internal/store"
	tunnelPkg "fullstackedorg/fullstacked/internal/tunnel"
	"fullstackedorg/fullstacked/types"
	"io"
	"net"
	nethttp "net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/util"
	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/client"
	formatconfig "github.com/go-git/go-git/v6/plumbing/format/config"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/protocol/packp"
	"github.com/go-git/go-git/v6/plumbing/storer"
	"github.com/go-git/go-git/v6/plumbing/transport"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

type GitFn = uint8

const (
	HasGit    GitFn = 0
	Init      GitFn = 1
	Head      GitFn = 2
	Status    GitFn = 3
	Add       GitFn = 4
	Log       GitFn = 5
	Commit    GitFn = 6
	Clone     GitFn = 7
	Pull      GitFn = 8
	Push      GitFn = 9
	Reset     GitFn = 10
	Branch    GitFn = 11
	Tags      GitFn = 12
	Checkout  GitFn = 13
	Merge     GitFn = 14
	Restore   GitFn = 15
	SetConfig GitFn = 16
	Fetch     GitFn = 17
	LFSFiles  GitFn = 18
	// like `git submodule update [--init] [--recursive]`
	SubmoduleUpdate GitFn = 19
	// what `fullstacked git` needs, see command.go
	Diff          GitFn = 20
	LocalBranches GitFn = 21
	CreateBranch  GitFn = 22
	DeleteBranch  GitFn = 23
	GetConfig     GitFn = 24
	// the CLI's credentials for a host, see credentials.go
	SetCredentials GitFn = 25
	ResetTo        GitFn = 26
	// like `git push origin --delete <branch>`
	DeleteRemoteBranch GitFn = 27
)

// 2026-06-15
// USE_CUSTOM_FS toggles the use of our custom filesystem wrapper (fs.go).
// When true, we avoid using go-git's Plain* methods which utilize os.Root
// under the hood (via go-billy's osfs). On macOS sandboxed environments,
// os.Root operations like fs.root.Stat can return permission denied
// instead of ErrNotExist, causing failures during git operations.
// It is also what keeps the git of a project in its folder: the Plain*
// methods go anywhere, so false is for debugging only.
var USE_CUSTOM_FS = true

func RequestAuth(ctx *types.Context, urlStr string, requestUser bool) (*types.GitAuth, error) {
	url, err := url.Parse(urlStr)
	if err != nil {
		return nil, err
	}

	if ctx.GitAuthsMutex == nil {
		ctx.GitAuthsMutex = &sync.Mutex{}
	}
	ctx.GitAuthsMutex.Lock()
	if ctx.GitAuths == nil {
		ctx.GitAuths = make(map[string]*types.GitAuth)
	}
	ctx.GitAuthsMutex.Unlock()

	ctx.GitAuthsMutex.Lock()
	auth := ctx.GitAuths[url.Host]
	ctx.GitAuthsMutex.Unlock()

	if !requestUser {
		return auth, nil
	}

	if ctx.PluginsMutex == nil {
		ctx.PluginsMutex = &sync.Mutex{}
	}
	ctx.PluginsMutex.Lock()
	if ctx.Plugins == nil {
		ctx.Plugins = make(map[uint8]*types.ContextPlugin)
	}
	ctx.PluginsMutex.Unlock()

	gitAuthPlugins := plugin.GetPluginsOfTypes(ctx, types.PluginTypeGitAuth)
	if len(gitAuthPlugins) == 0 && ctx.Host {
		saved, err := savedCredentials(url.Host)
		if err != nil {
			return nil, err
		}
		if saved == nil {
			return nil, fmt.Errorf("%s: %w", url.Host, transport.ErrAuthenticationRequired)
		}
		ctx.GitAuthsMutex.Lock()
		ctx.GitAuths[url.Host] = saved
		ctx.GitAuthsMutex.Unlock()
		return saved, nil
	}
	if len(gitAuthPlugins) == 0 {
		return nil, errors.New("no git auth plugins")
	}

	if len(gitAuthPlugins) > 1 {
		return nil, errors.New("not supporting multiple git auth plugins currently")
	}

	response, err := plugin.Call(ctx, gitAuthPlugins[0].Id, []types.SerializableData{url.Host})
	if err != nil {
		return nil, err
	}

	if len(response) == 0 || response[0].Type != types.OBJECT {
		return nil, errors.New("git auth plugin responded wrong data type")
	}

	gitAuth := types.GitAuth{}

	err = json.Unmarshal(response[0].Data.(types.DeserializedRawObject).Data, &gitAuth)
	if err != nil {
		return nil, err
	}

	ctx.GitAuthsMutex.Lock()
	ctx.GitAuths[url.Host] = &gitAuth
	ctx.GitAuthsMutex.Unlock()

	return &gitAuth, nil
}

type HTTPBasicAuth struct {
	GitAuth *types.GitAuth
}

func (a *HTTPBasicAuth) Authorizer(r *nethttp.Request) error {
	if a.GitAuth != nil && (a.GitAuth.Username != "" || a.GitAuth.Password != "") {
		r.SetBasicAuth(a.GitAuth.Username, a.GitAuth.Password)
	}

	return nil
}

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	if header.Fn == SetCredentials {
		response.Type = types.CoreResponseData
		return setCredentials(ctx, data[0].Data.(string), types.GitAuth{
			Username: data[1].Data.(string),
			Password: data[2].Data.(string),
		}, data[3].Data.(bool))
	}

	directoryIndex := 0
	if header.Fn == Clone {
		directoryIndex = 1
	}
	directory, err := path.Follow(ctx, data[directoryIndex].Data.(string))
	if err != nil {
		return err
	}

	switch header.Fn {
	case HasGit:
		response.Type = types.CoreResponseData
		response.Data = HasGitFn(ctx, directory)
		return nil
	case Init:
		response.Type = types.CoreResponseData
		return initFn(ctx, directory, data[1].Data.(string))
	case Head:
		response.Type = types.CoreResponseData
		head, err := HeadFn(ctx, directory)
		if err != nil {
			return err
		}
		response.Data = head
		return nil
	case Status:
		response.Type = types.CoreResponseData

		s, err := status(ctx, directory)
		if err == nil && len(data) > 1 && data[1].Type == types.BOOLEAN && data[1].Data.(bool) {
			s.Untracked, err = untrackedFolders(ctx, directory, s.Untracked)
		}
		if err != nil {
			return err
		}

		response.Data = s
		return nil
	case Add:
		response.Type = types.CoreResponseData
		return add(ctx, directory, data[1].Data.(string))
	case Log:
		response.Type = types.CoreResponseData
		logs, err := log(ctx, directory, int(data[1].Data.(float64)), optionalString(data, 2))
		if err != nil {
			return err
		}
		response.Data = logs

		return nil
	case Commit:
		response.Type = types.CoreResponseData

		author := GitAuthor{}

		json.Unmarshal(data[2].Data.(types.DeserializedRawObject).Data, &author)

		hash, err := commit(ctx, directory, data[1].Data.(string), author)
		if err != nil {
			return err
		}
		response.Data = hash

		return nil
	case Clone:
		response.Type = types.CoreResponseStream
		tunnel := ""
		proxy := (*GitProxy)(nil)

		// we need to pass the tunnel as param
		// tunnel name (host) can be generated randomly at runtime
		// we don't want to store the remote as a generated string (ie https://abshdj/repo/url.git)
		if len(data) > 2 && data[2].Type == types.STRING {
			tunnel = data[2].Data.(string)
		}

		if len(data) > 3 && data[3].Type == types.OBJECT {
			proxy = &GitProxy{}
			json.Unmarshal(data[3].Data.(types.DeserializedRawObject).Data, proxy)
		}

		into := len(data) > 4 && data[4].Type == types.BOOLEAN && data[4].Data.(bool)

		stream, err := clone(
			ctx,
			data[0].Data.(string),
			directory,
			tunnel,
			proxy,
			into,
		)
		if err != nil {
			return err
		}
		response.Stream = stream
		return nil
	case Pull:
		response.Type = types.CoreResponseStream
		tunnel := ""
		if len(data) > 1 && data[1].Type == types.STRING {
			tunnel = data[1].Data.(string)
		}
		stream, err := pull(ctx, directory, tunnel)
		if err != nil {
			return err
		}
		response.Stream = stream
		return nil
	case Push:
		response.Type = types.CoreResponseStream
		tunnel := ""
		if len(data) > 1 && data[1].Type == types.STRING {
			tunnel = data[1].Data.(string)
		}
		stream, err := push(ctx, directory, tunnel, optionalString(data, 2))
		if err != nil {
			return err
		}
		response.Stream = stream
		return nil
	case DeleteRemoteBranch:
		response.Type = types.CoreResponseStream
		stream, err := deleteRemoteBranch(ctx, directory, optionalString(data, 2), data[1].Data.(string))
		if err != nil {
			return err
		}
		response.Stream = stream
		return nil
	case Reset:
		response.Type = types.CoreResponseData

		files := []string{}
		hard := false
		if len(data) > 1 {
			hard = data[1].Data.(bool)
		}
		if len(data) > 2 {
			for _, f := range data[2:] {
				files = append(files, f.Data.(string))
			}
		}

		return reset(ctx, directory, hard, files)
	case Branch:
		response.Type = types.CoreResponseStream

		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				branches, err := branch(ctx, directory)
				if err != nil {
					store.StreamError(ctx, streamId, err)
					return
				}
				jsonBytes, _ := json.Marshal(branches)
				store.StreamChunk(ctx, streamId, jsonBytes, true)
			},
		}

		return nil
	case Tags:
		response.Type = types.CoreResponseStream

		local := len(data) > 1 && data[1].Type == types.BOOLEAN && data[1].Data.(bool)
		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				tags, err := tags(ctx, directory, local)
				if err != nil {
					store.StreamError(ctx, streamId, err)
					return
				}
				jsonBytes, _ := json.Marshal(tags)
				store.StreamChunk(ctx, streamId, jsonBytes, true)
			},
		}

		return nil
	case Checkout:
		response.Type = types.CoreResponseStream
		create := false
		if len(data) > 2 && data[2].Type == types.BOOLEAN {
			create = data[2].Data.(bool)
		}
		tunnel := ""
		if len(data) > 3 && data[3].Type == types.STRING {
			tunnel = data[3].Data.(string)
		}
		stream, err := checkout(
			ctx,
			directory,
			data[1].Data.(string),
			create,
			tunnel,
		)
		if err != nil {
			return err
		}
		response.Stream = stream
		return nil
	case Merge:
		response.Type = types.CoreResponseData
		return merge(ctx, directory, data[1].Data.(string))
	case Restore:
		response.Type = types.CoreResponseData
		files := []string{}
		if len(data) > 1 {
			for _, f := range data[1:] {
				files = append(files, f.Data.(string))
			}
		}
		return restore(ctx, directory, files)
	case Fetch:
		response.Type = types.CoreResponseStream
		tunnel := ""
		if len(data) > 1 && data[1].Type == types.STRING {
			tunnel = data[1].Data.(string)
		}
		response.Stream = fetch(ctx, directory, tunnel)
		return nil
	case SubmoduleUpdate:
		response.Type = types.CoreResponseStream
		init, recursive, tunnel := false, false, ""
		if len(data) > 1 && data[1].Type == types.BOOLEAN {
			init = data[1].Data.(bool)
		}
		if len(data) > 2 && data[2].Type == types.BOOLEAN {
			recursive = data[2].Data.(bool)
		}
		if len(data) > 3 && data[3].Type == types.STRING {
			tunnel = data[3].Data.(string)
		}
		response.Stream = submoduleUpdate(directory, init, recursive, tunnel)
		return nil
	case LFSFiles:
		response.Type = types.CoreResponseData
		files, err := lfsFiles(ctx, directory)
		if err != nil {
			return err
		}
		response.Data = files
		return nil
	case Diff:
		response.Type = types.CoreResponseData
		options := GitDiffOptions{}
		if err := json.Unmarshal(data[1].Data.(types.DeserializedRawObject).Data, &options); err != nil {
			return err
		}
		diff, err := diffFn(ctx, directory, options)
		if err != nil {
			return err
		}
		response.Data = diff
		return nil
	case LocalBranches:
		response.Type = types.CoreResponseData
		branches, err := localBranches(ctx, directory)
		if err != nil {
			return err
		}
		response.Data = branches
		return nil
	case CreateBranch:
		response.Type = types.CoreResponseData
		return createBranch(ctx, directory, data[1].Data.(string), optionalString(data, 2))
	case DeleteBranch:
		response.Type = types.CoreResponseData
		return deleteBranch(ctx, directory, data[1].Data.(string), data[2].Data.(bool))
	case ResetTo:
		response.Type = types.CoreResponseData
		return resetTo(ctx, directory, data[1].Data.(string), data[2].Data.(string))
	case GetConfig:
		response.Type = types.CoreResponseData
		value, err := getConfig(ctx, directory, data[1].Data.(string))
		if err != nil {
			return err
		}
		if value != nil {
			response.Data = *value
		}
		return nil
	case SetConfig:
		response.Type = types.CoreResponseData
		if len(data) > 3 && data[3].Type == types.BOOLEAN && data[3].Data.(bool) {
			return setUserConfig(ctx, data[1].Data.(string), data[2].Data.(string))
		}
		return setConfig(
			ctx,
			directory,
			data[1].Data.(string),
			data[2].Data.(string),
		)
	}

	return errors.New("unknown git function")
}

func optionalString(data []types.DeserializedData, index int) string {
	if len(data) > index && data[index].Type == types.STRING {
		return data[index].Data.(string)
	}
	return ""
}

func HasGitFn(ctx *types.Context, directory string) bool {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return false
	}
	_ = dir.Close()
	return true
}

func initFn(ctx *types.Context, directory string, url string) error {
	var repository *git.Repository
	var err error
	if USE_CUSTOM_FS {
		repository, err = CustomInit(ctx, directory, false, git.WithDefaultBranch(plumbing.Main))
	} else {
		repository, err = git.PlainInit(directory, false, git.WithDefaultBranch(plumbing.Main))
	}

	if err != nil {
		return err
	}

	defer repository.Close()
	if url == "" {
		return nil
	}

	_, err = repository.CreateRemote(&config.RemoteConfig{
		Name: "origin",
		URLs: []string{url},
	})

	return err
}

type GitHead struct {
	Branch string `json:"branch"`
	Hash   string `json:"hash"`
	Type   string `json:"type"`
}

type GitStatus struct {
	Head      GitHead             `json:"head"`
	Staged    map[string][]string `json:"staged"`
	Unstaged  map[string][]string `json:"unstaged"`
	Untracked []string            `json:"untracked"`
}

func HeadFn(ctx *types.Context, directory string) (GitHead, error) {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return GitHead{}, err
	}
	defer dir.Close()

	repository, err := dir.Repository()
	if err != nil {
		return GitHead{}, err
	}

	head, err := repository.Head()
	if err != nil {
		return GitHead{}, err
	}

	return GitHead{
		Branch: head.Name().Short(),
		Hash:   head.Hash().String(),
		Type:   head.Type().String(),
	}, nil
}

func statusCodeToString(statusCode git.StatusCode) string {
	switch statusCode {
	case git.Added:
		return "added"
	case git.Deleted:
		return "deleted"
	case git.Modified:
		return "modified"
	case git.Copied:
		return "copied"
	case git.Renamed:
		return "renamed"
	case git.Unmodified:
		return "unmodified"
	case git.Untracked:
		return "untracked"
	case git.UpdatedButUnmerged:
		return "unmerged"
	}

	return "unknown"
}

func status(ctx *types.Context, directory string) (GitStatus, error) {
	s := GitStatus{
		Staged:    map[string][]string{},
		Unstaged:  map[string][]string{},
		Untracked: []string{},
	}

	dir, err := OpenGitDirectory(ctx, directory)

	if err != nil {
		return s, err
	}
	defer dir.Close()

	repository, err := dir.Repository()

	if err != nil {
		return s, err
	}

	head, err := repository.Head()

	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		// no commit yet
		head, err = repository.Reference(plumbing.HEAD, false)
		if err == nil {
			s.Head = GitHead{Branch: head.Target().Short(), Type: head.Type().String()}
		}
	} else if err == nil {
		s.Head = GitHead{
			Branch: head.Name().Short(),
			Hash:   head.Hash().String(),
			Type:   head.Type().String(),
		}
	}

	if err != nil {
		return s, err
	}

	worktree, err := openWorktree(repository)

	if err != nil {
		return s, err
	}

	changes, err := worktree.Status()

	if err != nil {
		return s, err
	}

	for file, fileStatus := range changes {
		if fileStatus.Worktree == git.Untracked {
			s.Untracked = append(s.Untracked, file)
			continue
		}

		// a file staged, then edited again, is in both
		if fileStatus.Staging != git.Unmodified {
			name := statusCodeToString(fileStatus.Staging)
			s.Staged[name] = append(s.Staged[name], file)
		}
		if fileStatus.Worktree != git.Unmodified {
			name := statusCodeToString(fileStatus.Worktree)
			s.Unstaged[name] = append(s.Unstaged[name], file)
		}
	}

	return s, nil
}

func add(ctx *types.Context, directory string, path string) error {
	dir, err := OpenGitDirectory(ctx, directory)

	if err != nil {
		return err
	}
	defer dir.Close()

	repository, err := dir.Repository()

	if err != nil {
		return err
	}

	worktree, err := openWorktree(repository)

	if err != nil {
		return err
	}

	if err := dir.lfsStoreAdded(path); err != nil {
		return err
	}

	if path == "." {
		err = worktree.AddWithOptions(&git.AddOptions{
			All: true,
		})
	} else {

		_, err = worktree.Add(path)
	}

	if err != nil {
		return err
	}

	return dir.lfsRefreshIndex()
}

type GitAuthor struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type GitCommit struct {
	Hash    string    `json:"hash"`
	Author  GitAuthor `json:"author"`
	Date    string    `json:"date"`
	Message string    `json:"message"`
}

const DateFormat = "Mon Jan 2 15:04:05 2006 -0700"

// log is the n last commits of a revision, HEAD without one
func log(ctx *types.Context, directory string, n int, revision string) ([]GitCommit, error) {
	dir, err := OpenGitDirectory(ctx, directory)

	if err != nil {
		return nil, err
	}
	defer dir.Close()

	repository, err := dir.Repository()

	if err != nil {
		return nil, err
	}

	opts := git.LogOptions{}
	if revision != "" {
		commit, err := dir.commitAt(revision)
		if err != nil {
			return nil, err
		}
		opts.From = commit.Hash
	}

	iter, err := repository.Log(&opts)

	if err != nil {
		return nil, err
	}

	logs := []GitCommit{}
	for n > len(logs) {
		commit, err := iter.Next()

		if err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}

		logs = append(logs, GitCommit{
			Hash: commit.Hash.String(),
			Author: GitAuthor{
				Name:  commit.Author.Name,
				Email: commit.Author.Email,
			},
			Date:    commit.Author.When.Format(DateFormat),
			Message: strings.TrimSpace(commit.Message),
		})
	}

	return logs, nil
}

func commit(ctx *types.Context, directory string, message string, author GitAuthor) (string, error) {
	dir, err := OpenGitDirectory(ctx, directory)

	if err != nil {
		return "", err
	}
	defer dir.Close()

	repository, err := dir.Repository()

	if err != nil {
		return "", err
	}

	worktree, err := openWorktree(repository)

	if err != nil {
		return "", err
	}

	hash, err := worktree.Commit(message, &git.CommitOptions{
		Author: &object.Signature{
			Name:  author.Name,
			Email: author.Email,
			When:  time.Now(),
		},
	})

	if err != nil {
		return "", err
	}

	return hash.String(), nil
}

type GitStream struct {
	ctx      *types.Context
	streamId uint32
}

func (progress *GitStream) Write(p []byte) (n int, err error) {
	store.StreamChunk(progress.ctx, progress.streamId, p, false)
	return len(p), nil
}

type GitProxy struct {
	Url     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

func clone(
	ctx *types.Context,
	urlStr string,
	directory string,
	tunnel string,
	proxy *GitProxy,
	// in the directory itself when it is there already, and empty
	into bool,
) (*types.ResponseStream, error) {
	err := testHost(ctx, urlStr, tunnel, "", proxy)

	if err != nil {
		return nil, err
	}

	tempDir := &GitDirectory{Tunnel: tunnel, Proxy: proxy}

	url, err := url.Parse(urlStr)

	if err != nil {
		return nil, err
	}

	exists := fs.ExistsFn(directory)

	if exists && into {
		entries, err := os.ReadDir(directory)
		if err != nil {
			return nil, err
		}
		if len(entries) > 0 {
			return nil, fmt.Errorf("%s isn't empty", directory)
		}
	} else if exists {
		name := url.Path
		if name == "" {
			name = url.Opaque // C:\repo.git parses as the scheme c
		}
		directory = filepath.Join(directory, strings.TrimSuffix(filepath.Base(name), ".git"))
		// named by the url: it may be .. or a link
		if err := path.CheckInside(ctx, directory); err != nil {
			return nil, err
		}
		exists = fs.ExistsFn(directory)
	}

	processErr := func(ctx *types.Context, streamId uint32, err error, print bool) {
		if err == nil {
			return
		}

		if exists && into {
			// it was empty: all that is there comes from the clone
			entries, _ := os.ReadDir(directory)
			for _, entry := range entries {
				fs.RmInside(ctx, filepath.Join(directory, entry.Name()))
			}
		} else if !exists && err != transport.ErrEmptyRemoteRepository {
			fs.RmInside(ctx, directory)
		}

		if print {
			store.StreamChunk(ctx, streamId, []byte(err.Error()+"\n"), false)
		}
	}

	return &types.ResponseStream{
		Open: func(ctx *types.Context, streamId uint32) {

			options := git.CloneOptions{
				AllowEmptyRepo: true,
				URL:            urlStr,
				ClientOptions:  []client.Option{localRemotes(ctx)},
				Progress: &GitStream{
					ctx:      ctx,
					streamId: streamId,
				},
			}

			clientOpts, err := tempDir.getClientOptions(ctx, urlStr, false)
			if err == nil {
				options.ClientOptions = clientOpts
			}

			var cloneErr error
			var r *git.Repository
			if USE_CUSTOM_FS {
				r, cloneErr = CustomCloneContext(context.Background(), ctx, directory, &options)
			} else {
				r, cloneErr = git.PlainClone(directory, &options)
			}
			if cloneErr == nil && r != nil {
				saveProxyConfig(r, proxy)
			}
			if r != nil {
				_ = r.Close()
			}

			if cloneErr != nil {
				processErr(ctx, streamId, cloneErr, false)

				if errNeedsFreshAuth(cloneErr) {
					clientOpts, err = tempDir.getClientOptions(ctx, urlStr, true)
					if err == nil {
						options.ClientOptions = clientOpts
						if USE_CUSTOM_FS {
							r, cloneErr = CustomCloneContext(context.Background(), ctx, directory, &options)
						} else {
							r, cloneErr = git.PlainClone(directory, &options)
						}
						if cloneErr == nil && r != nil {
							saveProxyConfig(r, proxy)
						}
						if r != nil {
							_ = r.Close()
						}
					}
				}

				if errNeedsFreshAuth(cloneErr) {
					invalidateAuth(ctx, urlStr)
				}
				if cloneErr != nil {
					processErr(ctx, streamId, cloneErr, false)
					store.StreamError(ctx, streamId, cloneErr)
					return
				}
			}

			// the clone stays even when LFS files could not download:
			// a later checkout or pull downloads them
			if err := lfsPullDirectory(ctx, directory, tunnel, proxy, options.Progress); err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			store.StreamChunk(ctx, streamId, nil, true)
		},
	}, nil
}

func saveProxyConfig(r *git.Repository, proxy *GitProxy) {
	if proxy == nil {
		return
	}
	cfg, err := r.Config()
	if err != nil {
		return
	}
	if cfg.Raw == nil {
		cfg.Raw = formatconfig.New()
	}
	if proxy.Url != "" {
		cfg.Raw.SetOption("http", "", "proxy", proxy.Url)
	}
	if len(proxy.Headers) > 0 {
		sec := cfg.Raw.Section("http")
		if sec != nil {
			sec.RemoveOption("extraHeader")
		}
		for k, v := range proxy.Headers {
			cfg.Raw.AddOption("http", "", "extraHeader", fmt.Sprintf("%s: %s", k, v))
		}
	}
	_ = r.SetConfig(cfg)
}

func pull(ctx *types.Context, directory string, tunnel string) (*types.ResponseStream, error) {
	dir, err := OpenGitDirectory(ctx, directory)
	if err == nil {
		dir.Tunnel = tunnel
	}

	if err != nil {
		return nil, err
	}

	urlStr, err := dir.GetUrl()

	if err != nil {
		_ = dir.Close()
		return nil, err
	}

	err = testHost(ctx, urlStr, tunnel, directory, nil)

	if err != nil {
		_ = dir.Close()
		return nil, err
	}

	repository, err := dir.Repository()

	if err != nil {
		_ = dir.Close()
		return nil, err
	}

	head, err := repository.Head()

	if err != nil {
		_ = dir.Close()
		return nil, err
	}

	worktree, err := dir.Worktree()

	if err != nil {
		_ = dir.Close()
		return nil, err
	}
	return &types.ResponseStream{
		Open: func(ctx *types.Context, streamId uint32) {
			defer dir.Close()

			options := git.PullOptions{
				Progress: &GitStream{
					ctx:      ctx,
					streamId: streamId,
				},
				RemoteName:    "origin",
				ReferenceName: head.Name(),
				ClientOptions: []client.Option{localRemotes(ctx)},
			}

			clientOpts, err := dir.getClientOptions(ctx, urlStr, false)
			if err == nil {
				options.ClientOptions = clientOpts
			}

			err = worktree.Pull(&options)

			if errNeedsFreshAuth(err) {
				clientOpts, err = dir.getClientOptions(ctx, urlStr, true)
				if err == nil {
					options.ClientOptions = clientOpts
					err = worktree.Pull(&options)
				}
			}

			if errNeedsFreshAuth(err) {
				invalidateAuth(ctx, urlStr)
			}

			if errors.Is(err, git.NoErrAlreadyUpToDate) {
				err = nil
			}

			// also when up to date: retries files that could not download before
			if err == nil {
				err = dir.lfsPull(ctx, options.Progress)
			}

			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			store.StreamChunk(ctx, streamId, nil, true)
		},
	}, nil
}

// fetch updates every remote-tracking branch and every tag from origin
// without touching the worktree.
func fetch(ctx *types.Context, directory string, tunnel string) *types.ResponseStream {
	return &types.ResponseStream{
		Open: func(ctx *types.Context, streamId uint32) {
			dir, err := OpenGitDirectory(ctx, directory)
			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}
			defer dir.Close()
			dir.Tunnel = tunnel

			urlStr, err := dir.GetUrl()
			if err == nil {
				err = testHost(ctx, urlStr, tunnel, directory, nil)
			}
			if err == nil {
				err = dir.FetchAll(&GitStream{
					ctx:      ctx,
					streamId: streamId,
				})
			}

			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			store.StreamChunk(ctx, streamId, nil, true)
		},
	}
}

// push sends one branch, or all of them without one
func push(ctx *types.Context, directory string, tunnel string, branch string) (*types.ResponseStream, error) {
	refSpecs := []config.RefSpec{}
	if branch != "" {
		ref := plumbing.NewBranchReferenceName(branch)
		refSpecs = append(refSpecs, config.RefSpec(ref+":"+ref))
	}
	return onOrigin(ctx, directory, tunnel, func(dir *GitDirectory, send pushFn, progress *GitStream) error {
		// the LFS objects go first: pushed pointers must lead somewhere
		if err := dir.lfsPush(progress.ctx, progress); err != nil {
			return err
		}
		if err := send(refSpecs...); !errors.Is(err, git.NoErrAlreadyUpToDate) {
			return err
		}
		return nil
	})
}

// deleteRemoteBranch deletes a branch on origin, and what is known of it here
// (origin/<branch>). A local branch of that name stays.
func deleteRemoteBranch(ctx *types.Context, directory string, tunnel string, branch string) (*types.ResponseStream, error) {
	ref := plumbing.NewBranchReferenceName(branch)
	if err := ref.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", branch, err)
	}
	return onOrigin(ctx, directory, tunnel, func(dir *GitDirectory, send pushFn, _ *GitStream) error {
		err := send(config.RefSpec(":" + ref))
		// go-git has nothing to send for a branch origin doesn't have
		if errors.Is(err, git.NoErrAlreadyUpToDate) {
			_ = dir.repository.Storer.RemoveReference(plumbing.NewRemoteReferenceName("origin", branch))
			return fmt.Errorf("origin has no branch named %s", branch)
		}
		var refused packp.CommandStatusErr
		if errors.As(err, &refused) {
			return fmt.Errorf("origin refuses to delete %s: %s", branch, refused.Status)
		}
		return err
	})
}

type pushFn func(refSpecs ...config.RefSpec) error

// onOrigin runs an operation that pushes to origin: send signs in as needed
func onOrigin(
	ctx *types.Context,
	directory string,
	tunnel string,
	operation func(dir *GitDirectory, send pushFn, progress *GitStream) error,
) (*types.ResponseStream, error) {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return nil, err
	}
	dir.Tunnel = tunnel

	urlStr, err := dir.GetUrl()

	if err != nil {
		_ = dir.Close()
		return nil, err
	}

	err = testHost(ctx, urlStr, tunnel, directory, nil)

	if err != nil {
		_ = dir.Close()
		return nil, err
	}

	repository, err := dir.Repository()

	if err != nil {
		_ = dir.Close()
		return nil, err
	}

	return &types.ResponseStream{
		Open: func(ctx *types.Context, streamId uint32) {
			defer dir.Close()
			progress := &GitStream{
				ctx:      ctx,
				streamId: streamId,
			}

			send := func(refSpecs ...config.RefSpec) error {
				options := git.PushOptions{
					Progress:      progress,
					RefSpecs:      refSpecs,
					ClientOptions: []client.Option{localRemotes(ctx)},
				}

				clientOpts, err := dir.getClientOptions(ctx, urlStr, false)
				if err == nil {
					options.ClientOptions = clientOpts
				}

				err = repository.Push(&options)

				if errNeedsFreshAuth(err) {
					clientOpts, err = dir.getClientOptions(ctx, urlStr, true)
					if err == nil {
						options.ClientOptions = clientOpts
						err = repository.Push(&options)
					}
				}

				if errNeedsFreshAuth(err) {
					invalidateAuth(ctx, urlStr)
				}
				return err
			}

			if err := operation(dir, send, progress); err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			store.StreamChunk(ctx, streamId, nil, true)
		},
	}, nil
}

func reset(ctx *types.Context, directory string, hard bool, files []string) error {
	dir, err := OpenGitDirectory(ctx, directory)

	if err != nil {
		return err
	}
	defer dir.Close()

	repository, err := dir.Repository()

	if err != nil {
		return err
	}

	worktree, err := openWorktree(repository)

	if err != nil {
		return err
	}

	mode := git.MixedReset
	if hard {
		mode = git.HardReset
	}

	err = worktree.Reset(&git.ResetOptions{
		Files: files,
		Mode:  mode,
	})

	// a mixed reset leaves the worktree as it is
	if err != nil || !hard {
		return err
	}

	return dir.lfsPull(ctx, nil)
}

type GitBranch struct {
	Name   string `json:"name"`
	Remote bool   `json:"remote"`
	Local  bool   `json:"local"`
}

func refIteratorToReferenceSlice(iter storer.ReferenceIter) []*plumbing.Reference {
	refs := []*plumbing.Reference{}
	iter.ForEach(func(r *plumbing.Reference) error {
		refs = append(refs, r)
		return nil
	})

	return refs
}

func branch(ctx *types.Context, directory string) ([]GitBranch, error) {
	dir, err := OpenGitDirectory(ctx, directory)

	if err != nil {
		return nil, err
	}
	defer dir.Close()

	refsRemote, err := dir.LsRemote(ctx, "origin")

	if err != nil {
		return nil, err
	}

	repository, err := dir.Repository()

	if err != nil {
		return nil, err
	}

	branchIter, err := repository.Branches()

	if err != nil {
		return nil, err
	}

	refsLocal := refIteratorToReferenceSlice(branchIter)

	branches := []GitBranch{}
	mergeBranches := func(refs []*plumbing.Reference, remote bool) {
		for _, ref := range refs {
			if !ref.Name().IsBranch() {
				continue
			}

			index := -1
			for i, b := range branches {
				if b.Name == ref.Name().Short() {
					index = i
					break
				}
			}

			if index == -1 {
				index = len(branches)
				branches = append(branches, GitBranch{
					Name: ref.Name().Short(),
				})
			}

			if remote {
				branches[index].Remote = true
			} else {
				branches[index].Local = true
			}
		}
	}
	mergeBranches(refsRemote, true)
	mergeBranches(refsLocal, false)

	return branches, nil
}

type GitTag struct {
	Name   string `json:"name"`
	Hash   string `json:"hash"`
	Remote bool   `json:"remote"`
	Local  bool   `json:"local"`
}

// tags lists those of the repository, and of its origin unless local
func tags(ctx *types.Context, directory string, local bool) ([]GitTag, error) {
	dir, err := OpenGitDirectory(ctx, directory)

	if err != nil {
		return nil, err
	}
	defer dir.Close()

	refsRemote := []*plumbing.Reference{}
	if !local {
		refsRemote, err = dir.LsRemote(ctx, "origin")
		if err != nil {
			return nil, err
		}
	}

	repository, err := dir.Repository()

	if err != nil {
		return nil, err
	}

	tagsIter, err := repository.Tags()

	if err != nil {
		return nil, err
	}

	refsLocal := refIteratorToReferenceSlice(tagsIter)

	tags := []GitTag{}
	mergeTags := func(refs []*plumbing.Reference, remote bool) {
		for _, ref := range refs {
			if !ref.Name().IsTag() {
				continue
			}

			index := -1
			for i, b := range tags {
				if b.Name == ref.Name().Short() {
					index = i
					break
				}
			}

			if index == -1 {
				index = len(tags)
				tags = append(tags, GitTag{
					Name: ref.Name().Short(),
					Hash: ref.Hash().String(),
				})
			}

			if remote {
				tags[index].Remote = true
			} else {
				tags[index].Local = true
			}
		}
	}
	mergeTags(refsRemote, true)
	mergeTags(refsLocal, false)

	return tags, nil
}

func checkout(ctx *types.Context, directory string, ref string, create bool, tunnel string) (*types.ResponseStream, error) {
	return &types.ResponseStream{
		Open: func(ctx *types.Context, streamId uint32) {
			dir, err := OpenGitDirectory(ctx, directory)
			if err == nil {
				dir.Tunnel = tunnel
			}

			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}
			defer dir.Close()

			repository, err := dir.Repository()
			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			worktree, err := openWorktree(repository)
			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			// like `git checkout -b`, a new branch starts at HEAD and
			// carries local changes (staged, unstaged, untracked) over
			if create {
				err = worktree.Checkout(&git.CheckoutOptions{
					Branch: plumbing.NewBranchReferenceName(ref),
					Create: true,
					Keep:   true,
				})
				if err != nil {
					store.StreamError(ctx, streamId, err)
					return
				}
				store.StreamChunk(ctx, streamId, nil, true)
				return
			}

			refType, remote, err := dir.FindRefType(ctx, ref)
			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			progress := &GitStream{
				ctx:      ctx,
				streamId: streamId,
			}

			// go-git moves HEAD before it checks the worktree, so a refused
			// checkout (local changes) would leave HEAD on the target
			// while the files and index still match the previous ref
			previousHead, err := repository.Storer.Reference(plumbing.HEAD)
			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			switch refType {
			case RefCommit:
				// an unknown ref would otherwise parse to the zero hash,
				// which go-git silently checks out as master
				commit, resolveErr := dir.commitAt(ref)
				if resolveErr != nil {
					err = fmt.Errorf("cannot find branch, tag or commit %q", ref)
				} else {
					err = worktree.Checkout(&git.CheckoutOptions{
						Hash: commit.Hash,
					})
				}
			case RefTag:
				// a tag only known by the remote must be fetched before it can be resolved
				if remote {
					err = dir.FetchTag(ref, progress)
				}
				if err == nil {
					var commitHash plumbing.Hash
					commitHash, err = dir.TagCommit(ref)
					if err == nil {
						err = worktree.Checkout(&git.CheckoutOptions{
							Hash: commitHash,
						})
					}
				}
			case RefBranch:
				if remote {
					err = dir.FetchBranch(ref, progress)
				}
				if err == nil {
					err = worktree.Checkout(&git.CheckoutOptions{
						Branch: plumbing.NewBranchReferenceName(ref),
					})
				}
			}

			if err != nil {
				repository.Storer.SetReference(previousHead)
				store.StreamError(ctx, streamId, err)
				return
			}

			if err := dir.lfsPull(ctx, progress); err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			store.StreamChunk(ctx, streamId, nil, true)
		},
	}, nil
}

func merge(ctx *types.Context, directory string, branchName string) error {
	dir, err := OpenGitDirectory(ctx, directory)

	if err != nil {
		return err
	}
	defer dir.Close()

	branch, err := dir.Branch(branchName)

	if err != nil {
		// one of the remote's, as last fetched: origin/main
		branch, err = dir.repository.Reference(plumbing.ReferenceName("refs/remotes/"+branchName), true)
	}

	if err != nil {
		return fmt.Errorf("cannot find branch %q", branchName)
	}

	repository, err := dir.Repository()

	if err != nil {
		return err
	}

	err = repository.Merge(*branch, git.MergeOptions{})

	if err != nil {
		return err
	}

	worktree, err := dir.Worktree()

	if err != nil {
		return err
	}

	err = worktree.Reset(&git.ResetOptions{
		Mode: git.HardReset,
	})

	if err != nil {
		return err
	}

	return dir.lfsPull(ctx, nil)
}

// errNeedsFreshAuth reports whether the cached credentials of a host were refused: 401 (none or
// invalid) or 403 (valid, but not allowed). A 403 must re-ask the git-auth plugin too, as the
// app may have switched to another identity since the credentials were cached (a client
// switching accounts would otherwise keep pulling with the previous account's token).
func errNeedsFreshAuth(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, transport.ErrAuthenticationRequired.Error()) ||
		strings.Contains(msg, transport.ErrAuthorizationFailed.Error())
}

func invalidateAuth(ctx *types.Context, urlStr string) {
	u, err := url.Parse(urlStr)
	if err != nil {
		return
	}
	if ctx.GitAuthsMutex == nil {
		ctx.GitAuthsMutex = &sync.Mutex{}
	}
	ctx.GitAuthsMutex.Lock()
	if ctx.GitAuths != nil {
		delete(ctx.GitAuths, u.Host)
	}
	ctx.GitAuthsMutex.Unlock()
}

func testHost(ctx *types.Context, urlStr string, tunnel string, directory string, proxy *GitProxy) error {
	u, err := url.Parse(urlStr)
	if err != nil {
		return err
	}

	if u.Scheme != "http" && u.Scheme != "https" {
		return nil
	}

	var baseTransport nethttp.RoundTripper = nethttp.DefaultTransport
	var transport *nethttp.Transport

	var proxyURL *url.URL
	var proxyHeaders map[string]string

	// 1. Resolve basic transport
	if tunnel != "" {
		t := tunnelPkg.FindTunnel(tunnel)
		if t == nil {
			return errors.New("tunnel not found")
		}
		transport = &nethttp.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return t.Dial(ctx)
			},
		}
		baseTransport = transport
	} else if proxy != nil && proxy.Url != "" {
		proxyStr := proxy.Url
		if !strings.HasPrefix(proxyStr, "http://") && !strings.HasPrefix(proxyStr, "https://") {
			proxyStr = "http://" + proxyStr
		}
		var err error
		proxyURL, err = url.Parse(proxyStr)
		if err == nil {
			transport = nethttp.DefaultTransport.(*nethttp.Transport).Clone()
			baseTransport = transport
			proxyHeaders = proxy.Headers
		}
	} else if directory != "" {
		dir, err := OpenGitDirectory(ctx, directory)
		if err == nil {
			defer dir.Close()
			cfg, err := dir.repository.Config()
			if err == nil && cfg.Raw != nil {
				sec := cfg.Raw.Section("http")
				if sec != nil {
					proxyStr := sec.Option("proxy")
					if proxyStr != "" {
						var err error
						proxyURL, err = url.Parse(proxyStr)
						if err == nil {
							transport = nethttp.DefaultTransport.(*nethttp.Transport).Clone()
							baseTransport = transport

							// Extract extra headers
							extraHeaders := sec.OptionAll("extraHeader")
							if len(extraHeaders) > 0 {
								proxyHeaders = make(map[string]string)
								for _, header := range extraHeaders {
									parts := strings.SplitN(header, ":", 2)
									if len(parts) == 2 {
										proxyHeaders[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
									}
								}
							}
						}
					}
				}
			}
		}
	}

	// 3. Configure reverse proxy RoundTripper if proxyURL is present
	if proxyURL != nil {
		baseTransport = &reverseProxyRoundTripper{
			proxyURL:     proxyURL,
			proxyHeaders: proxyHeaders,
			base:         baseTransport,
		}
	}

	// 4. Add extra headers wrapping
	if proxy != nil && proxy.Url != "" {
		if len(proxy.Headers) > 0 {
			headersSlice := make([]string, 0, len(proxy.Headers))
			for k, v := range proxy.Headers {
				headersSlice = append(headersSlice, fmt.Sprintf("%s: %s", k, v))
			}
			baseTransport = &headerRoundTripper{
				base:    baseTransport,
				headers: headersSlice,
			}
		}
	} else if directory != "" {
		dir, err := OpenGitDirectory(ctx, directory)
		if err == nil {
			defer dir.Close()
			cfg, err := dir.repository.Config()
			if err == nil && cfg.Raw != nil {
				sec := cfg.Raw.Section("http")
				if sec != nil {
					extraHeaders := sec.OptionAll("extraHeader")
					if len(extraHeaders) > 0 {
						baseTransport = &headerRoundTripper{
							base:    baseTransport,
							headers: extraHeaders,
						}
					}
				}
			}
		}
	}

	client := nethttp.Client{
		Timeout:   5 * time.Second,
		Transport: baseTransport,
	}

	resp, err := client.Head(fmt.Sprintf("%s://%s", u.Scheme, u.Host))
	if err != nil {
		return err
	}

	return resp.Body.Close()
}

func parseConfigKey(key string) (section, subsection, option string, err error) {
	parts := strings.Split(key, ".")
	if len(parts) < 2 || strings.Contains(key, "\n") {
		return "", "", "", fmt.Errorf("invalid config key: %s", key)
	}
	if len(parts) == 2 {
		return parts[0], "", parts[1], nil
	}
	return parts[0], strings.Join(parts[1:len(parts)-1], "."), parts[len(parts)-1], nil
}

// setConfig edits the file itself: Repository.SetConfig writes the fields
// go-git knows (remote.*, branch.*, user.*, core.*) over cfg.Raw.
func setConfig(ctx *types.Context, directory string, key string, value string) error {
	var repo *git.Repository
	var err error
	if USE_CUSTOM_FS {
		repo, err = CustomOpen(ctx, directory)
	} else {
		repo, err = git.PlainOpen(directory)
	}
	if err != nil {
		return err
	}
	defer repo.Close()

	section, subsection, option, err := parseConfigKey(key)
	if err != nil {
		return err
	}

	storage, ok := repo.Storer.(*filesystem.Storage)
	if !ok {
		return errors.New("the repository has no config file")
	}
	fsys := storage.Filesystem()

	raw, err := readRawConfig(fsys)
	if err != nil {
		return err
	}
	raw.SetOption(section, subsection, option, value)

	content := bytes.Buffer{}
	if err := formatconfig.NewEncoder(&content).Encode(raw); err != nil {
		return err
	}
	// one that go-git can't read would end every operation on the repository
	if _, err := config.ReadConfig(bytes.NewReader(content.Bytes())); err != nil {
		return fmt.Errorf("invalid value for %s: %w", key, err)
	}

	return util.WriteFile(fsys, configFile, content.Bytes(), 0644)
}

const configFile = "config"

// readRawConfig reads .git/config as it is written, empty when there is none.
func readRawConfig(fsys billy.Filesystem) (*formatconfig.Config, error) {
	raw := formatconfig.New()
	content, err := util.ReadFile(fsys, configFile)
	if errors.Is(err, os.ErrNotExist) {
		return raw, nil
	}
	if err != nil {
		return nil, err
	}
	return raw, formatconfig.NewDecoder(bytes.NewReader(content)).Decode(raw)
}

func restore(ctx *types.Context, directory string, paths []string) error {
	dir, err := OpenGitDirectory(ctx, directory)

	if err != nil {
		return err
	}
	defer dir.Close()

	worktree, err := dir.Worktree()

	if err != nil {
		return err
	}

	err = worktree.Restore(&git.RestoreOptions{
		Staged:   true,
		Worktree: true,
		Files:    paths,
	})

	if err != nil {
		return err
	}

	return dir.lfsPull(ctx, nil)
}
