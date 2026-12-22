package bundle

import "testing"

// fullstacked/typescript and fullstacked/agent resolve only with their prefix:
// a project's own typescript (or agent) package from npm stays its own.
func TestLibModulePrefixOnly(t *testing.T) {
	cases := []struct {
		specifier string
		name      string
		lib       bool
	}{
		{"fullstacked/typescript", "typescript", true},
		{"node:fullstacked/typescript", "typescript", true},
		{"typescript", "typescript", false},
		{"fullstacked/agent", "agent", true},
		{"agent", "agent", false},
		{"git", "git", true},
		{"fullstacked/git", "git", true},
		{"node:fs", "fs", true},
		{"left-pad", "left-pad", false},
	}
	for _, c := range cases {
		name, lib := libModuleName(c.specifier)
		if name != c.name || lib != c.lib {
			t.Errorf("libModuleName(%q) = %q, %v; want %q, %v", c.specifier, name, lib, c.name, c.lib)
		}
	}
	for name := range libPrefixOnly {
		if _, ok := libModules[name]; !ok {
			t.Errorf("%s is prefix-only but not a lib module", name)
		}
		entry := libEntryOf(name)
		if got, ok := libModuleName(entry); !ok || got != name {
			t.Errorf("the transform entry %q of %s does not resolve to it", entry, name)
		}
	}
}
