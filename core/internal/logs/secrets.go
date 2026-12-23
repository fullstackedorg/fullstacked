package logs

import (
	"regexp"
	"sort"
	"strings"
)

var (
	secretName = regexp.MustCompile(`(?i)token|secret|key|pass|pwd|auth|credential|cookie|session|dsn|private`)
	// postgres://user:password@host
	urlPassword = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]*:)[^\s/@]+@`)
	// an address alone: AUTH_URL
	plainURL = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://[^\s@?#]+$`)
	bearer   = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
)

// hider hides, in a text, the secrets of a context's environment, under their
// names, the password of an address and an Authorization header's value
func hider(env map[string]string) func(string) string {
	secrets := []string{}
	for name, value := range env {
		secret := secretName.MatchString(name) && !plainURL.MatchString(value) && name != "PWD" && name != "OLDPWD"
		// a short value would hide words
		if len(value) >= 8 && (secret || urlPassword.MatchString(value)) {
			secrets = append(secrets, name)
		}
	}
	// one may hold another
	sort.Slice(secrets, func(i, j int) bool {
		a, b := secrets[i], secrets[j]
		return len(env[a]) > len(env[b]) || (len(env[a]) == len(env[b]) && a < b)
	})
	replacements := []string{}
	for _, name := range secrets {
		replacements = append(replacements, env[name], "["+name+"]")
	}
	replacer := strings.NewReplacer(replacements...)
	return func(text string) string {
		text = replacer.Replace(text)
		text = urlPassword.ReplaceAllString(text, "$1[hidden]@")
		return bearer.ReplaceAllString(text, "$1 [hidden]")
	}
}
