package typescript

import (
	"embed"
	"io/fs"
	"strings"
	"sync"
)

// The types of the core's modules (fullstacked/git...), which tsc finds in any
// project without installing them: they are those of the modules it runs with.
// Written by the build (generate-lib-types.ts).
//
//go:embed modules
var modulesEmbed embed.FS

// providedModules is modules' files by their path under node_modules, such as
// "fullstacked/package.json".
var providedModules = sync.OnceValue(func() map[string]string {
	files := map[string]string{}
	fs.WalkDir(modulesEmbed, "modules", func(file string, entry fs.DirEntry, err error) error {
		name := strings.TrimPrefix(file, "modules/")
		if err != nil || entry.IsDir() || !strings.Contains(name, "/") {
			return err
		}
		contents, err := modulesEmbed.ReadFile(file)
		files[name] = string(contents)
		return err
	})
	return files
})
