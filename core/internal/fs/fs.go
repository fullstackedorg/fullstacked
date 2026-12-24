package fs

import (
	"errors"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

type FsFn = uint8

const (
	Exists            FsFn = 0
	Stats             FsFn = 1
	ReadFile          FsFn = 2
	ReadDir           FsFn = 3
	Mkdir             FsFn = 4
	Rm                FsFn = 5
	WriteFile         FsFn = 6
	Rename            FsFn = 7
	Copy              FsFn = 8
	CreateWriteStream FsFn = 9
	AppendFile        FsFn = 10
	CreateReadStream  FsFn = 11
	// what changes in a folder, or to a file: "changes" events
	WatchPath FsFn = 12
	RealPath  FsFn = 13
)

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	switch header.Fn {
	case Exists:
		filePath, err := path.Follow(ctx, data[0].Data.(string))
		response.Type = types.CoreResponseData
		response.Data = err == nil && ExistsFn(filePath)
		return nil
	case Stats:
		filePath, err := path.Follow(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		stats, err := StatsFn(filePath)
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		response.Data = stats
		return nil
	case ReadFile:
		filePath, err := path.Follow(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		contents, err := ReadFileFn(filePath)
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		response.Data = contents
		return nil
	case ReadDir:
		filePath, err := path.Follow(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		recursive := data[1].Data.(bool)
		items := (any)(nil)
		if recursive {
			items, err = ReadDirFnRecursive(filePath)
		} else {
			items, err = ReadDirFn(filePath)
		}
		if err != nil {
			return err
		}
		response.Data = items
		response.Type = types.CoreResponseData
		return nil
	case Mkdir:
		filePath, err := path.Follow(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		return MkdirFn(filePath)
	case Rm:
		response.Type = types.CoreResponseData
		return RmInside(ctx, path.ResolveWithContext(ctx, data[0].Data.(string)))
	case WriteFile:
		filePath, err := path.Follow(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData

		var contents []byte
		switch data[1].Type {
		case types.STRING:
			contents = []byte(data[1].Data.(string))
		case types.BUFFER:
			contents = data[1].Data.([]byte)
		}

		return WriteFileFn(filePath, contents)
	case AppendFile:
		filePath, err := path.Follow(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData

		var contents []byte
		switch data[1].Type {
		case types.STRING:
			contents = []byte(data[1].Data.(string))
		case types.BUFFER:
			contents = data[1].Data.([]byte)
		}

		return AppendFileFn(filePath, contents)
	case Rename:
		from, err := path.FollowParent(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		to, err := path.FollowParent(ctx, data[1].Data.(string))
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		return RenameFn(from, to)
	case Copy:
		from, err := path.Follow(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		to, err := path.Follow(ctx, data[1].Data.(string))
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		return CopyFn(from, to, func(p string) error { return path.CheckInside(ctx, p) })
	case CreateWriteStream:
		name := data[0].Data.(string)

		var openErr error
		var file *os.File
		openedChan := make(chan struct{})

		response.Type = types.CoreResponseStream
		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				defer close(openedChan)
				// here: the page opens the stream when it wants, its links may
				// have changed since the call
				var filePath string
				filePath, openErr = path.Follow(ctx, name)
				if openErr != nil {
					store.StreamEvent(ctx, streamId, "error", []types.SerializableData{openErr.Error()}, true)
					return
				}
				dir := filepath.Dir(filePath)
				if !ExistsFn(dir) {
					MkdirFn(dir)
				}

				file, openErr = os.Create(filePath)
				if openErr != nil {
					store.StreamEvent(ctx, streamId, "error", []types.SerializableData{openErr.Error()}, true)
				}
			},
			Write: func(ctx *types.Context, streamId uint32, data []byte) {
				<-openedChan
				if openErr != nil {
					return
				}
				if file == nil {
					return
				}
				_, err := file.Write(data)
				if err != nil {
					store.StreamEvent(ctx, streamId, "error", []types.SerializableData{err.Error()}, true)
				}
			},
			Close: func(ctx *types.Context, streamId uint32) {
				<-openedChan
				if file != nil {
					file.Close()
					file = nil
				}
			},
		}
		return nil
	case RealPath:
		real, err := path.Real(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		response.Data = real
		return nil
	case WatchPath:
		if len(data) < 2 {
			return errors.New("watch requires a path and if it is recursive")
		}
		watched, err := path.Follow(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		if _, err := os.Stat(watched); err != nil {
			return err
		}
		ignored := []string{}
		for _, name := range data[2:] {
			ignored = append(ignored, name.Data.(string))
		}
		response.Type = types.CoreResponseStream
		response.Stream = watchStream(watched, data[1].Data.(bool), ignored)
		return nil
	case CreateReadStream:
		// path, start, end (inclusive, -1 for the end of the file), chunk
		// size. The file is opened here so that an error rejects the call:
		// the stream carries the bytes only.
		if len(data) < 4 {
			return errors.New("createReadStream requires path, start, end and chunk size")
		}
		filePath, err := path.Follow(ctx, data[0].Data.(string))
		if err != nil {
			return err
		}
		start := int64(data[1].Data.(float64))
		end := int64(data[2].Data.(float64))
		chunkSize := int(data[3].Data.(float64))
		if chunkSize <= 0 {
			chunkSize = 64 * 1024
		}

		file, err := os.Open(filePath)
		if err != nil {
			return err
		}
		if start > 0 {
			if _, err := file.Seek(start, io.SeekStart); err != nil {
				file.Close()
				return err
			}
		}

		reading := &fileReading{}
		closeFile := sync.OnceFunc(func() { file.Close() })

		response.Type = types.CoreResponseStream
		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				defer closeFile()
				readFileStream(ctx, streamId, file, start, end, chunkSize, reading)
			},
			// the core removes the stream right after: once this returns,
			// the reader pushes nothing more (a chunk for a removed stream
			// is a panic of store.StreamChunk)
			Close: func(ctx *types.Context, streamId uint32) {
				reading.mu.Lock()
				reading.closed = true
				reading.mu.Unlock()
				closeFile()
			},
		}
		return nil
	}

	return errors.New("unkown fs function")
}

func ExistsFn(p string) bool {
	_, err := os.Stat(p)
	if err == nil {
		return true
	}
	return false
}

type GoFileInfo struct {
	Name      string
	Size      int64
	ATime     int64
	MTime     int64
	CTime     int64
	BirthTime int64
	IsDir     bool
	Mode      os.FileMode
}

func StatsFn(p string) (GoFileInfo, error) {
	fileInfo, err := os.Stat(p)

	if err != nil {
		return GoFileInfo{}, err
	}

	atime, mtime, ctime, birthtime := getStatTimes(p, fileInfo)
	perm := fileInfo.Mode().Perm()
	if runtime.GOOS == "windows" {
		perm = perm & 0666
	}

	return GoFileInfo{
		Name:      fileInfo.Name(),
		Size:      fileInfo.Size(),
		ATime:     atime,
		MTime:     mtime,
		CTime:     ctime,
		BirthTime: birthtime,
		IsDir:     fileInfo.IsDir(),
		Mode:      perm,
	}, nil
}

func ReadFileFn(p string) ([]byte, error) {
	stat, err := StatsFn(p)
	if err != nil {
		return nil, err
	}

	if stat.IsDir {
		return nil, errors.New("path is directory")
	}

	return os.ReadFile(p)
}

func WriteFileFn(p string, data []byte) error {
	return os.WriteFile(p, data, 0644)
}

func AppendFileFn(p string, data []byte) error {
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

func ReadDirFn(p string) ([]GoFileInfo, error) {
	items := []GoFileInfo{}

	entries, err := os.ReadDir(p)

	if err != nil {
		return items, err
	}

	for _, item := range entries {
		items = append(items, GoFileInfo{
			Name:  item.Name(),
			IsDir: item.IsDir(),
		})
	}

	if runtime.GOOS == "windows" {
		slices.SortFunc(items, func(a GoFileInfo, b GoFileInfo) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
	}

	return items, nil
}

func ReadDirFnRecursive(p string) ([]GoFileInfo, error) {
	items := []GoFileInfo{}

	err := filepath.WalkDir(p, func(itemPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		name, _ := filepath.Rel(p, itemPath)

		if name == "." {
			return nil
		}

		items = append(items, GoFileInfo{
			Name:  name,
			IsDir: d.IsDir(),
		})

		return nil
	})

	return items, err
}

func MkdirFn(p string) error {
	return os.MkdirAll(p, 0755)
}

// RmInside is RmFn for a path of a context: a link is removed itself, and
// nothing is through one that leads outside
func RmInside(ctx *types.Context, p string) error {
	if err := path.CheckParentInside(ctx, p); err != nil {
		return err
	}
	return RmFn(p)
}

func RmFn(p string) error {
	err := os.RemoveAll(p)
	if err != nil && runtime.GOOS == "windows" {
		// A packaged (MSIX) app sees AppData through a redirection that the
		// handle relative calls of RemoveAll do not get right: a directory
		// fails with "unlinkat <dir>: is a directory". Paths go through it.
		return removeAllPaths(p)
	}
	return err
}

// removeAllPaths removes p and its contents with path based calls only.
// Links are removed, not followed.
func removeAllPaths(p string) error {
	err := os.Remove(p)
	if err == nil || os.IsNotExist(err) {
		return nil
	}

	info, statErr := os.Lstat(p)
	if os.IsNotExist(statErr) {
		return nil
	}
	if statErr != nil || !info.IsDir() {
		return err
	}

	entries, readErr := os.ReadDir(p)
	if readErr != nil {
		return readErr
	}

	var entryErr error
	for _, entry := range entries {
		if err := removeAllPaths(filepath.Join(p, entry.Name())); err != nil && entryErr == nil {
			entryErr = err
		}
	}

	err = os.Remove(p)
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	if entryErr != nil {
		return entryErr
	}
	return err
}

func CreateFn(p string) (*os.File, error) {
	return os.Create(p)
}

func RenameFn(p string, p2 string) error {
	return os.Rename(p, p2)
}

// CopyFn copies what links lead to, at any depth: follow refuses the ones the
// caller may not read or write through.
func CopyFn(src string, dst string, follow func(string) error) error {
	for _, p := range []string{src, dst} {
		if err := follow(p); err != nil {
			return err
		}
	}

	srcStat, err := os.Stat(src)
	if err != nil {
		return err
	}

	if !srcStat.IsDir() {
		return copyFileFn(src, dst)
	}

	err = os.MkdirAll(dst, srcStat.Mode())
	if err != nil {
		return err
	}

	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())

		err = CopyFn(srcPath, dstPath, follow)
		if err != nil {
			return err
		}
	}

	return nil
}

func copyFileFn(src string, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}

	srcStat, err := os.Stat(src)
	if err != nil {
		return err
	}

	dir := filepath.Dir(dst)
	if !ExistsFn(dir) {
		MkdirFn(dir)
	}

	return os.WriteFile(dst, data, srcStat.Mode())
}

// streams the bytes [start, end] of an open file in chunks of chunkSize,
// the end with the last chunk; the frames backpressure blocks it while the
// page is behind, closed stops it when the page destroys the stream. A read
// error ends the stream early (the page sees fewer bytes).
func readFileStream(
	ctx *types.Context,
	streamId uint32,
	file *os.File,
	start int64,
	end int64,
	chunkSize int,
	reading *fileReading,
) {
	remaining := int64(-1)
	if end >= 0 {
		remaining = end - max(start, 0) + 1
		if remaining <= 0 {
			store.StreamChunk(ctx, streamId, nil, true)
			return
		}
	}

	chunk := make([]byte, chunkSize)
	for {
		size := chunkSize
		if remaining >= 0 && int64(size) > remaining {
			size = int(remaining)
		}
		n, err := io.ReadFull(file, chunk[:size])
		if remaining >= 0 {
			remaining -= int64(n)
		}
		last := err != nil || remaining == 0
		reading.mu.Lock()
		if reading.closed {
			reading.mu.Unlock()
			return
		}
		store.StreamChunk(ctx, streamId, chunk[:n], last)
		reading.mu.Unlock()
		if last {
			return
		}
	}
}

// closed by the page (the stream's Close), under the lock of the pushes
type fileReading struct {
	mu     sync.Mutex
	closed bool
}
