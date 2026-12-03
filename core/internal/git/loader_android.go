package git

// Android lets no app list /data, and go-git's default loader for local
// remotes (a path or file:// url) walks the path from / through os.Root:
// every local clone, fetch and push failed with "permission denied". The
// custom filesystem opens the path whole, like USE_CUSTOM_FS elsewhere.

import "github.com/go-git/go-git/v6/plumbing/transport"

func init() {
	transport.DefaultLoader = transport.NewFilesystemLoader(NewCustomFS("/"), false)
}
