package git

// lfs_api.go talks to the Git LFS server: the batch API, then the basic
// transfers to the hrefs it gives.
//
// https://github.com/git-lfs/git-lfs/blob/main/docs/api/batch.md
// https://github.com/git-lfs/git-lfs/blob/main/docs/api/basic-transfers.md

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	nethttp "net/http"
	"net/url"
	"strings"

	"fullstackedorg/fullstacked/types"

	formatconfig "github.com/go-git/go-git/v6/plumbing/format/config"
)

const lfsMediaType = "application/vnd.git-lfs+json"

// the batch API takes at most 100 objects per request
const lfsBatchSize = 100

type lfsBatchRequest struct {
	Operation string       `json:"operation"`
	Transfers []string     `json:"transfers"`
	Objects   []lfsPointer `json:"objects"`
	HashAlgo  string       `json:"hash_algo"`
}

type lfsAction struct {
	Href   string            `json:"href"`
	Header map[string]string `json:"header"`
}

type lfsBatchObject struct {
	lfsPointer
	// "download", or "upload" and "verify". The server leaves the
	// action out when there is nothing to transfer.
	Actions map[string]lfsAction `json:"actions"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type lfsBatchResponse struct {
	Objects []lfsBatchObject `json:"objects"`
}

func (object lfsBatchObject) err() error {
	if object.Error == nil {
		return nil
	}
	return fmt.Errorf("Git LFS object %s: %s (%d)", object.Oid, object.Error.Message, object.Error.Code)
}

// lfsBatch asks the LFS server where to download ("download") or upload
// ("upload") the objects
func (r *GitDirectory) lfsBatch(ctx *types.Context, endpoint string, operation string, objects []lfsPointer) (*lfsBatchResponse, error) {
	body, err := json.Marshal(lfsBatchRequest{
		Operation: operation,
		Transfers: []string{"basic"},
		Objects:   objects,
		HashAlgo:  "sha256",
	})
	if err != nil {
		return nil, err
	}

	send := func(requestUser bool) (*nethttp.Response, error) {
		request, err := nethttp.NewRequest("POST", endpoint+"/objects/batch", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Accept", lfsMediaType)
		request.Header.Set("Content-Type", lfsMediaType)

		auth, err := RequestAuth(ctx, endpoint, requestUser)
		if err != nil && requestUser {
			return nil, err
		}
		(&HTTPBasicAuth{GitAuth: auth}).Authorizer(request)

		client, err := r.lfsClient(true)
		if err != nil {
			return nil, err
		}
		return client.Do(request)
	}

	response, err := send(false)
	if err == nil && lfsNeedsFreshAuth(response) {
		response.Body.Close()
		response, err = send(true)
	}
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	if lfsNeedsFreshAuth(response) {
		invalidateAuth(ctx, endpoint)
	}

	if response.StatusCode != nethttp.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
		return nil, fmt.Errorf("Git LFS server %s responded %s: %s", redactURL(endpoint), response.Status, strings.TrimSpace(string(message)))
	}

	batch := &lfsBatchResponse{}
	if err := json.NewDecoder(response.Body).Decode(batch); err != nil {
		return nil, fmt.Errorf("Git LFS server %s responded an invalid batch: %w", redactURL(endpoint), err)
	}

	return batch, nil
}

func lfsNeedsFreshAuth(response *nethttp.Response) bool {
	return response.StatusCode == nethttp.StatusUnauthorized || response.StatusCode == nethttp.StatusForbidden
}

// lfsAct sends a request to an href the LFS server gave, with the headers
// it gave for it. Transfers are often served by another host (object
// storage): our credentials only go to the LFS server itself, and only
// when it gave no Authorization header.
func (r *GitDirectory) lfsAct(
	ctx *types.Context,
	endpoint string,
	action lfsAction,
	method string,
	body io.Reader,
	size int64,
	headers map[string]string,
) (*nethttp.Response, error) {
	request, err := nethttp.NewRequest(method, action.Href, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.ContentLength = size
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	for key, value := range action.Header {
		request.Header.Set(key, value)
	}

	remoteHost := sameHost(action.Href, endpoint)
	if remoteHost && request.Header.Get("Authorization") == "" {
		auth, _ := RequestAuth(ctx, endpoint, false)
		(&HTTPBasicAuth{GitAuth: auth}).Authorizer(request)
	}

	client, err := r.lfsClient(remoteHost)
	if err != nil {
		return nil, err
	}
	return client.Do(request)
}

func lfsResponseErr(response *nethttp.Response, oid string, what string) error {
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	message, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
	return fmt.Errorf("Git LFS object %s: %s responded %s: %s", oid, what, response.Status, strings.TrimSpace(string(message)))
}

func (r *GitDirectory) lfsDownloadObject(ctx *types.Context, store lfsStore, endpoint string, object lfsBatchObject) error {
	if err := object.err(); err != nil {
		return err
	}

	action, ok := object.Actions["download"]
	if !ok {
		if store.has(object.lfsPointer) {
			return nil
		}
		return fmt.Errorf("Git LFS server gave no download for object %s", object.Oid)
	}

	response, err := r.lfsAct(ctx, endpoint, action, "GET", nil, 0, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode != nethttp.StatusOK {
		return lfsResponseErr(response, object.Oid, "download")
	}

	return store.write(object.lfsPointer, response.Body)
}

func (r *GitDirectory) lfsUploadObject(ctx *types.Context, store lfsStore, endpoint string, object lfsBatchObject) error {
	if err := object.err(); err != nil {
		return err
	}

	// no action: the server has the object already
	action, ok := object.Actions["upload"]
	if !ok {
		return nil
	}

	content, err := store.open(object.Oid)
	if err != nil {
		return fmt.Errorf("Git LFS object %s is not in .git/lfs/objects, it cannot be uploaded: %w", object.Oid, err)
	}
	defer content.Close()

	response, err := r.lfsAct(ctx, endpoint, action, "PUT", content, object.Size, map[string]string{
		"Content-Type": "application/octet-stream",
	})
	if err != nil {
		return err
	}
	err = lfsResponseErr(response, object.Oid, "upload")
	response.Body.Close()
	if err != nil {
		return err
	}

	verify, ok := object.Actions["verify"]
	if !ok {
		return nil
	}

	body, err := json.Marshal(object.lfsPointer)
	if err != nil {
		return err
	}
	response, err = r.lfsAct(ctx, endpoint, verify, "POST", bytes.NewReader(body), int64(len(body)), map[string]string{
		"Accept":       lfsMediaType,
		"Content-Type": lfsMediaType,
	})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return lfsResponseErr(response, object.Oid, "verify")
}

// lfsClient sends requests through the repository's tunnel or proxy.
// Requests to another host than the remote skip the tunnel and the
// repository's extra headers.
func (r *GitDirectory) lfsClient(remoteHost bool) (*nethttp.Client, error) {
	roundTripper, _, err := r.roundTripper(remoteHost)
	if err != nil {
		return nil, err
	}
	return &nethttp.Client{Transport: roundTripper}, nil
}

func sameHost(a string, b string) bool {
	urlA, errA := url.Parse(a)
	urlB, errB := url.Parse(b)
	return errA == nil && errB == nil && strings.EqualFold(urlA.Host, urlB.Host)
}

// lfsEndpoint finds the LFS server of origin, like git-lfs: lfs.url or
// remote.origin.lfsurl in the git config, then lfs.url in .lfsconfig,
// then <remote>.git/info/lfs.
func (r *GitDirectory) lfsEndpoint(lfs *lfsFS) (string, error) {
	repository, err := r.Repository()
	if err != nil {
		return "", err
	}

	if cfg, err := repository.Config(); err == nil && cfg.Raw != nil {
		if endpoint := cfg.Raw.Section("lfs").Option("url"); endpoint != "" {
			return strings.TrimSuffix(endpoint, "/"), nil
		}
		if endpoint := cfg.Raw.Section("remote").Subsection("origin").Option("lfsurl"); endpoint != "" {
			return strings.TrimSuffix(endpoint, "/"), nil
		}
	}

	if file, err := lfs.base.Open(".lfsconfig"); err == nil {
		lfsConfig := formatconfig.New()
		err = formatconfig.NewDecoder(bufio.NewReader(file)).Decode(lfsConfig)
		file.Close()
		if err == nil {
			if endpoint := lfsConfig.Section("lfs").Option("url"); endpoint != "" {
				return strings.TrimSuffix(endpoint, "/"), nil
			}
		}
	}

	remoteUrl, err := r.GetUrl()
	if err != nil {
		return "", err
	}

	endpoint, ok := lfsEndpointFromRemote(remoteUrl)
	if !ok {
		return "", fmt.Errorf("cannot find the Git LFS server of remote %q: set lfs.url", redactURL(remoteUrl))
	}
	return endpoint, nil
}

// lfsEndpointFromRemote derives the LFS server from the remote url:
// https://host/owner/repo(.git) and git@host:owner/repo.git both give
// https://host/owner/repo.git/info/lfs. Credentials in an http(s) url
// stay, an ssh user does not.
func lfsEndpointFromRemote(remoteUrl string) (string, bool) {
	var host, repoPath string
	var user *url.Userinfo
	scheme := "https"

	if u, err := url.Parse(remoteUrl); err == nil && u.Host != "" {
		switch u.Scheme {
		case "http", "https":
			scheme = u.Scheme
			host = u.Host
			user = u.User
		case "ssh", "git+ssh", "ssh+git":
			host = u.Hostname()
		default:
			return "", false
		}
		repoPath = u.Path
	} else if user, rest, ok := strings.Cut(remoteUrl, "@"); ok && !strings.ContainsAny(user, "/:") {
		// scp-like ssh: git@host:owner/repo.git
		host, repoPath, ok = strings.Cut(rest, ":")
		if !ok || host == "" {
			return "", false
		}
	} else {
		return "", false
	}

	repoPath = "/" + strings.Trim(repoPath, "/")
	if repoPath == "/" {
		return "", false
	}
	if !strings.HasSuffix(repoPath, ".git") {
		repoPath += ".git"
	}

	endpoint := url.URL{Scheme: scheme, User: user, Host: host, Path: repoPath + "/info/lfs"}
	return endpoint.String(), true
}

// redactURL hides the password of a url, for error messages
func redactURL(urlStr string) string {
	u, err := url.Parse(urlStr)
	if err != nil {
		return "<invalid url>"
	}
	return u.Redacted()
}
