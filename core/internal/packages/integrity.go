package packages

import (
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"strings"
)

// integrityCheck hashes a download as it is read and compares it with the
// package's integrity: an SRI string ("sha512-<base64>", several possible,
// any one matching is enough), or the registry's hex sha1 shasum. An empty
// integrity checks nothing.
type integrityCheck struct {
	expected []expectedHash
	hashes   map[string]hash.Hash
}

type expectedHash struct {
	algorithm string
	sum       []byte
}

var integrityAlgorithms = map[string]func() hash.Hash{
	"sha512": sha512.New,
	"sha384": sha512.New384,
	"sha256": sha256.New,
	"sha1":   sha1.New,
}

func newIntegrityCheck(integrity string) (*integrityCheck, error) {
	check := &integrityCheck{hashes: map[string]hash.Hash{}}
	for _, part := range strings.Fields(integrity) {
		algorithm, encoded, found := strings.Cut(part, "-")
		var sum []byte
		var err error
		if found {
			// options after "?" are ignored, as in SRI
			encoded, _, _ = strings.Cut(encoded, "?")
			sum, err = base64.StdEncoding.DecodeString(encoded)
		} else if len(part) == 40 {
			algorithm = "sha1"
			sum, err = hex.DecodeString(part)
		} else {
			err = errors.New("unknown format")
		}
		newHash, known := integrityAlgorithms[algorithm]
		if err != nil || !known {
			// an algorithm npm doesn't know is skipped, not trusted
			continue
		}
		check.expected = append(check.expected, expectedHash{algorithm, sum})
		if _, ok := check.hashes[algorithm]; !ok {
			check.hashes[algorithm] = newHash()
		}
	}
	if strings.TrimSpace(integrity) != "" && len(check.expected) == 0 {
		return nil, fmt.Errorf("integrity %q can't be checked", integrity)
	}
	return check, nil
}

func (c *integrityCheck) Write(p []byte) (int, error) {
	for _, h := range c.hashes {
		h.Write(p)
	}
	return len(p), nil
}

func (c *integrityCheck) verify() error {
	if len(c.expected) == 0 {
		return nil
	}
	for _, e := range c.expected {
		if subtle.ConstantTimeCompare(c.hashes[e.algorithm].Sum(nil), e.sum) == 1 {
			return nil
		}
	}
	return errors.New("the download doesn't match its integrity")
}

// npmAlias splits an alias's range ("npm:@openai/codex@0.179.0-linux-x64")
// into the package it installs and that package's range
func npmAlias(spec string) (string, string, bool) {
	rest, ok := strings.CutPrefix(spec, "npm:")
	if !ok || rest == "" {
		return "", "", false
	}
	// the version's "@", not a scope's
	at := strings.LastIndex(rest, "@")
	if at <= 0 {
		return rest, "latest", true
	}
	return rest[:at], rest[at+1:], true
}

// lockedName is the package in a lockfile folder: its name field for an
// alias, the folder's name otherwise
func lockedName(dep LockDependency, folder string) string {
	if dep.Name != "" {
		return dep.Name
	}
	return folder
}

// aliasedName is the lockfile's name field: set only for an alias, as npm
func aliasedName(realName, folder string) string {
	if realName == folder {
		return ""
	}
	return realName
}
