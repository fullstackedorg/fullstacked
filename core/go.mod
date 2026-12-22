module fullstackedorg/fullstacked

go 1.27

// Node generates and uses RSA keys from 512 bits, Go refuses them under
// 1024 by default (crypto/rsa, used by internal/crypto)
godebug rsa1024min=0

// Windows: esbuild follows a junction only when Go reports it as a symbolic
// link, as before Go 1.23. npm links workspaces and linked packages with them.
godebug winsymlink=0

require (
	github.com/Masterminds/semver/v3 v3.5.0 // direct
	github.com/andybalholm/brotli v1.2.6 // direct
	github.com/cloudflare/circl v1.6.5 // direct
	github.com/coder/acp-go-sdk v0.20.0
	github.com/coder/websocket v1.8.15 // direct
	github.com/evanw/esbuild v0.28.2 // direct
	github.com/go-git/go-billy/v6 v6.0.0-alpha.2 // direct
	github.com/go-git/go-git/v6 v6.0.0-alpha.5 // direct
	github.com/klauspost/compress v1.20.5 // direct
	github.com/microsoft/TypeScript/tsc v0.0.0
	golang.org/x/crypto v0.57.0 // direct
	golang.org/x/net v0.59.0 // direct
	golang.org/x/sys v0.50.0 // direct
)

require (
	github.com/Microsoft/go-winio v0.6.4 // indirect
	github.com/ProtonMail/go-crypto v1.4.1 // indirect
	github.com/emirpasic/gods v1.18.1 // indirect
	github.com/go-git/gcfg/v2 v2.0.2 // indirect
	github.com/kevinburke/ssh_config v1.6.0 // indirect
	github.com/klauspost/cpuid/v2 v2.4.0 // indirect
	github.com/pjbgf/sha1cd v0.6.0 // indirect
	github.com/sergi/go-diff v1.4.0 // indirect
	github.com/zeebo/xxh3 v1.1.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace github.com/microsoft/TypeScript/tsc v0.0.0 => ./typescript/tsc
