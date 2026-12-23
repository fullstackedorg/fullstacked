package bundle

import (
	"encoding/base64"
	"encoding/json"
	"fullstackedorg/fullstacked/internal/fs"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Where a line of what a page runs comes from in the project: what a stack
// names is the bundle, or a module of transform mode once transformed.
//
// - In transform mode a module is served with its source map.
// - A bundle has none: esbuild writes the name of each file above its code.
//   The line in that file is known when its code reads the same there. A
//   production build (--build) has neither: its positions stay as they are.

// Source is a place in a project's files
type Source struct {
	File string
	// 0 when only the file is known
	Line int
	// the line's code, as it runs
	Code string
}

func (source Source) String() string {
	if source.File == "" || source.Line == 0 {
		return source.File
	}
	return source.File + ":" + strconv.Itoa(source.Line)
}

// a place in a stack: http://localhost:9000/index.js:12:5
var stackPlace = regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^/\s()]+(/[^\s():?#]*)(?:\?[^\s():]*)?:(\d+):(\d+)`)

// the runtime's own files, in what InSources writes
const libSource = "fullstacked:"

// what the runtime serves for itself: the script that sends the logs
const ownScripts = "/@fullstacked/"

// InSources is a text (a stack, usually) with the places it names in the
// project's files, and the first of these that is the project's own
func InSources(ctx *types.Context, text string) (string, Source) {
	first := Source{}
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	for _, line := range lines {
		own := false
		line = stackPlace.ReplaceAllStringFunc(line, func(place string) string {
			parts := stackPlace.FindStringSubmatch(place)
			own = own || strings.HasPrefix(parts[1], ownScripts)
			lineNumber, _ := strconv.Atoi(parts[2])
			column, _ := strconv.Atoi(parts[3])
			source, ok := sourceOf(ctx, parts[1], lineNumber, column)
			if !ok {
				return strings.TrimPrefix(parts[1], "/") + ":" + parts[2] + ":" + parts[3]
			}
			if first.File == "" && !strings.HasPrefix(source.File, libSource) {
				first = source
			}
			return source.String()
		})
		if !own {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n"), first
}

func sourceOf(ctx *types.Context, pagePath string, line int, column int) (Source, bool) {
	if ctx.Transform {
		if strings.HasPrefix(pagePath, transformLibPrefix) {
			return Source{File: libSource + strings.TrimPrefix(pagePath, transformLibPrefix)}, true
		}
		_, contents, handled := ServeTransform(ctx, pagePath)
		if !handled || contents == nil {
			return Source{}, false
		}
		return fromSourceMap(pagePath, string(contents), line, column)
	}

	file := filepath.Join(ctx.Directories.Build, filepath.FromSlash(pagePath))
	if rel, err := filepath.Rel(ctx.Directories.Build, file); err != nil || strings.HasPrefix(rel, "..") {
		return Source{}, false
	}
	built := builtFile(file)
	if built == nil {
		return Source{}, false
	}
	return built.source(ctx, line)
}

// builtBundle is a file of out/, with where each of its sources starts
type builtBundle struct {
	modTime time.Time
	size    int64
	lines   []string
	starts  []int
	files   []string
}

var (
	bundledFiles = map[string]*builtBundle{}
	bundledMutex sync.Mutex
	bundledFrom  = regexp.MustCompile(`^// (\S.*\.\w+)$`)
)

const maxBundledFiles = 8

func builtFile(file string) *builtBundle {
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		return nil
	}
	bundledMutex.Lock()
	defer bundledMutex.Unlock()
	if known := bundledFiles[file]; known != nil && known.modTime.Equal(info.ModTime()) && known.size == info.Size() {
		return known
	}
	contents, err := fs.ReadFileFn(file)
	if err != nil {
		return nil
	}
	read := &builtBundle{modTime: info.ModTime(), size: info.Size(), lines: strings.Split(string(contents), "\n")}
	for i, line := range read.lines {
		if !strings.HasPrefix(line, "// ") {
			continue
		}
		if from := bundledFrom.FindStringSubmatch(line); from != nil {
			read.starts = append(read.starts, i+1)
			read.files = append(read.files, from[1])
		}
	}
	if len(bundledFiles) >= maxBundledFiles {
		clear(bundledFiles)
	}
	bundledFiles[file] = read
	return read
}

func (built *builtBundle) source(ctx *types.Context, line int) (Source, bool) {
	at := sort.SearchInts(built.starts, line+1) - 1
	if at < 0 || line > len(built.lines) {
		return Source{}, false
	}
	name := built.files[at]
	if lib, ok := strings.CutPrefix(name, "lib:/lib/"); ok {
		return Source{File: libSource + lib}, true
	}
	code := strings.TrimSpace(built.lines[line-1])
	file, found := projectSource(ctx, name)
	if !found {
		return Source{File: name, Code: code}, true
	}
	return Source{File: file, Line: lineOf(filepath.Join(ctx.Directories.Root, file), code), Code: code}, true
}

// projectSource is a file esbuild names from the folder the runtime runs in,
// from the project's folder
func projectSource(ctx *types.Context, name string) (string, bool) {
	parts := strings.Split(filepath.ToSlash(name), "/")
	for i := range parts {
		if parts[i] == ".." {
			continue
		}
		file := filepath.Join(parts[i:]...)
		if info, err := os.Stat(filepath.Join(ctx.Directories.Root, file)); err == nil && !info.IsDir() {
			return filepath.ToSlash(file), true
		}
	}
	return "", false
}

// what esbuild writes its own way: quotes, spaces and the ends of statements
var sameCode = strings.NewReplacer(" ", "", "\t", "", "\r", "", "'", `"`, "`", `"`, ";", "")

// lineOf is the line of file that has this code, 0 unless there is one only
func lineOf(file string, code string) int {
	code = sameCode.Replace(code)
	if len(code) < 4 {
		return 0
	}
	contents, err := fs.ReadFileFn(file)
	if err != nil {
		return 0
	}
	found := 0
	for i, line := range strings.Split(string(contents), "\n") {
		if sameCode.Replace(line) != code {
			continue
		}
		if found != 0 {
			return 0
		}
		found = i + 1
	}
	return found
}

const inlineSourceMap = "sourceMappingURL=data:application/json;base64,"

func fromSourceMap(pagePath string, contents string, line int, column int) (Source, bool) {
	_, encoded, ok := cutLast(contents, inlineSourceMap)
	if !ok {
		return Source{}, false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return Source{}, false
	}
	sourceMap := struct {
		Mappings string `json:"mappings"`
	}{}
	if json.Unmarshal(decoded, &sourceMap) != nil {
		return Source{}, false
	}
	original := originalLine(sourceMap.Mappings, line, column)
	if original == 0 {
		return Source{}, false
	}
	source := Source{File: strings.TrimPrefix(pagePath, "/"), Line: original}
	if lines := strings.Split(contents, "\n"); line <= len(lines) {
		source.Code = strings.TrimSpace(lines[line-1])
	}
	return source, true
}

func cutLast(text string, separator string) (string, string, bool) {
	at := strings.LastIndex(text, separator)
	if at < 0 {
		return text, "", false
	}
	return text[:at], text[at+len(separator):], true
}

const base64Digits = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// originalLine reads the mappings of a source map (a module of transform mode
// has one source): the source's line for a line and a column, 0 for none
func originalLine(mappings string, line int, column int) int {
	sourceLine, found := 0, 0
	for i, segments := range strings.Split(mappings, ";") {
		generated := 0
		for _, segment := range strings.Split(segments, ",") {
			fields := decodeVLQ(segment)
			if len(fields) == 0 {
				continue
			}
			generated += fields[0]
			if len(fields) < 4 {
				continue
			}
			sourceLine += fields[2]
			if i+1 == line && (generated < column || found == 0) {
				found = sourceLine + 1
			}
		}
		if i+1 >= line {
			break
		}
	}
	return found
}

func decodeVLQ(segment string) []int {
	fields := []int{}
	value, shift := 0, 0
	for _, char := range segment {
		digit := strings.IndexRune(base64Digits, char)
		if digit < 0 {
			return nil
		}
		value |= (digit & 31) << shift
		if digit&32 != 0 {
			shift += 5
			continue
		}
		if value&1 != 0 {
			value = -(value >> 1)
		} else {
			value >>= 1
		}
		fields = append(fields, value)
		value, shift = 0, 0
	}
	return fields
}
