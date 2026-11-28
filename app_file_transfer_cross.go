package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ys-ll/uniterm/backend/session"
)

// fileStreamSession is implemented by file-transfer backends (such as SFTP)
// that support streaming reads/writes without buffering entire files in memory
// or writing temp files to the local disk.
type fileStreamSession interface {
	fileTransferSession
	OpenFileReader(ctx context.Context, remotePath string) (io.ReadCloser, int64, error)
	OpenFileWriter(ctx context.Context, remotePath string, mode os.FileMode, size int64) (io.WriteCloser, error)
	MkdirAll(ctx context.Context, remoteDir string) error
	WalkRemoteDir(ctx context.Context, remoteRoot string, fn func(relPath string, info os.FileInfo, openReader func() (io.ReadCloser, error)) error) error
}

type crossTransferTask struct {
	id           string
	srcSessionID string
	dstSessionID string
	srcPath      string
	dstPath      string
	recursive    bool
	removeSource bool

	ctx    context.Context
	cancel context.CancelFunc

	pauseMu       sync.Mutex
	pauseCond     *sync.Cond
	paused        bool
	activeClosers []io.Closer

	progress atomic.Int64
	total    atomic.Int64

	lastProgressMu sync.Mutex
	lastProgressAt time.Time
}

func newCrossTransferTask(id, srcSID, srcPath, dstSID, dstPath string, recursive, removeSource bool) *crossTransferTask {
	ctx, cancel := context.WithCancel(context.Background())
	t := &crossTransferTask{
		id:           id,
		srcSessionID: srcSID,
		dstSessionID: dstSID,
		srcPath:      srcPath,
		dstPath:      dstPath,
		recursive:    recursive,
		removeSource: removeSource,
		ctx:          ctx,
		cancel:       cancel,
	}
	t.pauseCond = sync.NewCond(&t.pauseMu)
	return t
}

func (t *crossTransferTask) waitIfPaused() error {
	t.pauseMu.Lock()
	defer t.pauseMu.Unlock()
	for t.paused {
		if t.ctx.Err() != nil {
			return t.ctx.Err()
		}
		t.pauseCond.Wait()
	}
	return t.ctx.Err()
}

func (t *crossTransferTask) pause() {
	t.pauseMu.Lock()
	if !t.paused {
		t.paused = true
		t.emit(map[string]any{"event": "paused"})
	}
	t.pauseMu.Unlock()
}

func (t *crossTransferTask) resume() {
	t.pauseMu.Lock()
	if t.paused {
		t.paused = false
		t.pauseCond.Broadcast()
		t.emit(map[string]any{"event": "resumed"})
	}
	t.pauseMu.Unlock()
}

func (t *crossTransferTask) setActiveClosers(closers ...io.Closer) {
	t.pauseMu.Lock()
	t.activeClosers = closers
	canceled := t.ctx.Err() != nil
	t.pauseMu.Unlock()
	if canceled {
		for _, c := range closers {
			if c != nil {
				_ = c.Close()
			}
		}
	}
}

func (t *crossTransferTask) doCancel() {
	t.pauseMu.Lock()
	t.paused = false
	t.cancel()
	closers := t.activeClosers
	t.activeClosers = nil
	t.pauseCond.Broadcast()
	t.pauseMu.Unlock()
	for _, c := range closers {
		if c != nil {
			_ = c.Close()
		}
	}
}

func (t *crossTransferTask) emit(payload map[string]any) {
	if session.TransferEventSink == nil {
		return
	}
	payload["type"] = "sftp:transfer"
	payload["sessionId"] = t.dstSessionID
	payload["taskId"] = t.id
	session.TransferEventSink(t.dstSessionID, payload)
}

func (t *crossTransferTask) emitProgressThrottled() {
	t.lastProgressMu.Lock()
	now := time.Now()
	if !t.lastProgressAt.IsZero() && now.Sub(t.lastProgressAt) < 100*time.Millisecond {
		t.lastProgressMu.Unlock()
		return
	}
	t.lastProgressAt = now
	t.lastProgressMu.Unlock()

	t.emit(map[string]any{
		"event":    "progress",
		"progress": t.progress.Load(),
		"total":    t.total.Load(),
	})
}

// SftpCrossTransfer streams a file or directory directly from srcSessionID to
// dstSessionID through Go memory (zero local temp files). When removeSource is
// true (cut/move), the source is removed only after zero-error completion.
func (a *App) SftpCrossTransfer(srcSessionID, srcPath, dstSessionID, dstPath string, recursive, removeSource bool) (string, error) {
	if srcSessionID == "" || dstSessionID == "" {
		return "", errors.New("source and destination session IDs are required")
	}
	if srcPath == "" || dstPath == "" {
		return "", errors.New("source and destination paths are required")
	}
	if srcSessionID == dstSessionID && path.Clean(srcPath) == path.Clean(dstPath) {
		return "", errors.New("source and destination are identical")
	}

	srcFS, err := a.getSftp(srcSessionID)
	if err != nil {
		return "", fmt.Errorf("source session: %w", err)
	}
	dstFS, err := a.getSftp(dstSessionID)
	if err != nil {
		return "", fmt.Errorf("destination session: %w", err)
	}

	taskID := fmt.Sprintf("cross-%d", a.crossTransferSeq.Add(1))
	task := newCrossTransferTask(taskID, srcSessionID, srcPath, dstSessionID, dstPath, recursive, removeSource)

	a.crossTransfersMu.Lock()
	if a.crossTransfers == nil {
		a.crossTransfers = make(map[string]*crossTransferTask)
	}
	a.crossTransfers[taskID] = task
	a.crossTransfersMu.Unlock()

	task.emit(map[string]any{
		"event":        "start",
		"tfType":       "cross",
		"name":         path.Base(srcPath),
		"total":        int64(0),
		"localPath":    srcPath,
		"remotePath":   dstPath,
		"srcSessionId": srcSessionID,
		"removeSource": removeSource,
		"fileCount":    0,
	})

	go a.runCrossTransfer(task, srcFS, dstFS)
	return taskID, nil
}

func (a *App) handleCrossTransferControl(taskID, action string) (bool, error) {
	a.crossTransfersMu.Lock()
	task := a.crossTransfers[taskID]
	a.crossTransfersMu.Unlock()
	if task == nil {
		return false, nil
	}
	switch action {
	case "cancel":
		task.doCancel()
	case "pause":
		task.pause()
	case "resume":
		task.resume()
	}
	return true, nil
}

func (a *App) runCrossTransfer(task *crossTransferTask, srcFS, dstFS fileTransferSession) {
	defer func() {
		task.cancel()
		a.crossTransfersMu.Lock()
		delete(a.crossTransfers, task.id)
		a.crossTransfersMu.Unlock()
	}()

	var failedFiles []session.FileFailure
	var completedFiles int
	var fileCount int
	var err error

	srcStream, srcOK := srcFS.(fileStreamSession)
	dstStream, dstOK := dstFS.(fileStreamSession)

	switch {
	case srcOK && dstOK && task.recursive:
		completedFiles, fileCount, failedFiles, err = a.crossTransferDir(task, srcStream, dstStream)
	case srcOK && dstOK && !task.recursive:
		err = a.crossTransferSingleStream(task, srcStream, dstStream, task.srcPath, task.dstPath, true)
	case !task.recursive:
		if err = task.waitIfPaused(); err == nil {
			var data []byte
			data, err = srcFS.GetContent(task.srcPath)
			if err == nil {
				task.total.Store(int64(len(data)))
				if err = task.waitIfPaused(); err == nil {
					err = dstFS.PutContent(task.dstPath, data)
					if err == nil {
						task.progress.Store(int64(len(data)))
					}
				}
			}
		}
	default:
		err = errors.New("recursive cross-session transfer requires SFTP on both sessions")
	}

	if task.ctx.Err() != nil {
		task.emit(map[string]any{
			"event":  "complete",
			"status": "cancelled",
		})
		return
	}

	if err != nil {
		task.emit(map[string]any{
			"event":  "complete",
			"status": "error",
			"error":  err.Error(),
		})
		return
	}

	if len(failedFiles) > 0 {
		task.emit(map[string]any{
			"event":          "complete",
			"status":         "error",
			"error":          fmt.Sprintf("%d file(s) failed", len(failedFiles)),
			"failedFiles":    failedFiles,
			"completedFiles": completedFiles,
			"fileCount":      fileCount,
		})
		return
	}

	if task.removeSource {
		if rmErr := srcFS.Remove(task.srcPath, task.recursive); rmErr != nil {
			task.emit(map[string]any{
				"event":  "complete",
				"status": "error",
				"error":  fmt.Sprintf("transfer succeeded but remove source failed: %v", rmErr),
			})
			return
		}
	}

	task.emit(map[string]any{
		"event":    "progress",
		"progress": task.progress.Load(),
		"total":    task.total.Load(),
	})

	donePayload := map[string]any{
		"event":  "complete",
		"status": "done",
	}
	if fileCount > 0 {
		donePayload["fileCount"] = fileCount
		donePayload["completedFiles"] = completedFiles
		donePayload["failedFiles"] = []session.FileFailure{}
	}
	task.emit(donePayload)
}

func streamPipeWithPauseCancel(task *crossTransferTask, reader io.ReadCloser, writer io.WriteCloser, buf []byte) error {
	task.setActiveClosers(reader, writer)
	defer task.setActiveClosers()

	for {
		if err := task.waitIfPaused(); err != nil {
			_ = writer.Close()
			return err
		}
		n, readErr := reader.Read(buf)
		if n > 0 {
			written := 0
			for written < n {
				w, writeErr := writer.Write(buf[written:n])
				written += w
				task.progress.Add(int64(w))
				task.emitProgressThrottled()
				if writeErr != nil {
					_ = writer.Close()
					return writeErr
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = writer.Close()
			return readErr
		}
	}
	return writer.Close()
}

func (a *App) crossTransferSingleStream(task *crossTransferTask, src, dst fileStreamSession, srcPath, dstPath string, setTotal bool) error {
	if err := task.waitIfPaused(); err != nil {
		return err
	}
	reader, size, err := src.OpenFileReader(task.ctx, srcPath)
	if err != nil {
		return err
	}
	defer reader.Close()

	if setTotal && size >= 0 {
		task.total.Store(size)
	}

	writer, err := dst.OpenFileWriter(task.ctx, dstPath, 0o644, size)
	if err != nil {
		return err
	}

	return streamPipeWithPauseCancel(task, reader, writer, make([]byte, 128*1024))
}

func (a *App) crossTransferDir(task *crossTransferTask, src, dst fileStreamSession) (completed, fileCount int, failed []session.FileFailure, err error) {
	type fileEntry struct {
		rel      string
		target   string
		size     int64
		openRead func() (io.ReadCloser, error)
	}
	var dirs []string
	var files []fileEntry
	var totalBytes int64

	srcBase := path.Base(path.Clean(task.srcPath))
	if srcBase == "/" || srcBase == "." || srcBase == "" {
		srcBase = "archive"
	}

	walkErr := src.WalkRemoteDir(task.ctx, task.srcPath, func(relPath string, info os.FileInfo, openReader func() (io.ReadCloser, error)) error {
		targetPath, jerr := crossJoinRel(task.dstPath, srcBase, relPath)
		if jerr != nil {
			return jerr
		}
		if info != nil && info.IsDir() {
			dirs = append(dirs, targetPath)
			return nil
		}
		var sz int64
		if info != nil {
			sz = info.Size()
		}
		totalBytes += sz
		files = append(files, fileEntry{
			rel:      relPath,
			target:   targetPath,
			size:     sz,
			openRead: openReader,
		})
		return nil
	})
	if walkErr != nil {
		return 0, 0, nil, walkErr
	}

	fileCount = len(files)
	task.total.Store(totalBytes)
	task.emit(map[string]any{
		"event":     "progress",
		"progress":  int64(0),
		"total":     totalBytes,
		"fileCount": fileCount,
	})

	// Ensure root destination directory exists even if WalkRemoteDir only emitted children.
	if err := dst.MkdirAll(task.ctx, task.dstPath); err != nil {
		return 0, fileCount, nil, err
	}
	for _, d := range dirs {
		if err := task.waitIfPaused(); err != nil {
			return completed, fileCount, failed, err
		}
		if err := dst.MkdirAll(task.ctx, d); err != nil {
			return completed, fileCount, failed, err
		}
	}

	buf := make([]byte, 128*1024)
	for _, f := range files {
		if err := task.waitIfPaused(); err != nil {
			return completed, fileCount, failed, err
		}
		task.emit(map[string]any{
			"event":          "file-start",
			"file":           f.rel,
			"name":           path.Base(f.rel),
			"completedFiles": completed,
			"fileCount":      fileCount,
		})
		ferr := copyEntryStream(task, dst, f.openRead, f.target, f.size, buf)
		if task.ctx.Err() != nil {
			return completed, fileCount, failed, task.ctx.Err()
		}
		if ferr != nil {
			failed = append(failed, session.FileFailure{Path: f.rel, Error: ferr.Error()})
			task.emit(map[string]any{
				"event":          "file-failed",
				"file":           f.rel,
				"error":          ferr.Error(),
				"completedFiles": completed,
				"fileCount":      fileCount,
			})
			continue
		}
		completed++
		task.emit(map[string]any{
			"event":          "file-done",
			"file":           f.rel,
			"completedFiles": completed,
			"fileCount":      fileCount,
		})
	}
	return completed, fileCount, failed, nil
}

func copyEntryStream(task *crossTransferTask, dst fileStreamSession, openReader func() (io.ReadCloser, error), targetPath string, size int64, buf []byte) error {
	reader, err := openReader()
	if err != nil {
		return err
	}
	defer reader.Close()

	writer, err := dst.OpenFileWriter(task.ctx, targetPath, 0o644, size)
	if err != nil {
		return err
	}

	return streamPipeWithPauseCancel(task, reader, writer, buf)
}

// crossJoinRel strips srcBase (added by WalkRemoteDir's archiveRelPath) so
// recursive transfers land directly inside dstRoot without double-nesting,
// while rejecting path-traversal segments.
func crossJoinRel(dstRoot, srcBase, relPath string) (string, error) {
	cleanRel := path.Clean(filepath.ToSlash(relPath))
	if cleanRel == ".." || strings.HasPrefix(cleanRel, "../") || strings.Contains(cleanRel, "/../") || path.IsAbs(cleanRel) {
		return "", fmt.Errorf("unsafe relative path %q in transfer", relPath)
	}
	cleanDst := path.Clean(dstRoot)
	if cleanRel == srcBase || cleanRel == "." || cleanRel == "" {
		return cleanDst, nil
	}
	if strings.HasPrefix(cleanRel, srcBase+"/") {
		return path.Join(cleanDst, strings.TrimPrefix(cleanRel, srcBase+"/")), nil
	}
	return path.Join(cleanDst, cleanRel), nil
}
