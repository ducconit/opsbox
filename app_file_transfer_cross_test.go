package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ys-ll/uniterm/backend/session"
)

type stubFileStreamSession struct {
	id          string
	status      session.SessionStatus
	mu          sync.Mutex
	files       map[string][]byte
	dirs        map[string]bool
	putDelay    time.Duration
	removeErr   error
	removed     []string
	failOnPath  string
	readFactory func(ctx context.Context, remotePath string) (io.ReadCloser, int64, error)
}

func newStubStreamSession(id string) *stubFileStreamSession {
	return &stubFileStreamSession{
		id:     id,
		status: session.StatusConnected,
		files:  make(map[string][]byte),
		dirs:   make(map[string]bool),
	}
}

func (s *stubFileStreamSession) ID() string                                  { return s.id }
func (s *stubFileStreamSession) Type() string                                { return "sftp" }
func (s *stubFileStreamSession) Title() string                               { return s.id }
func (s *stubFileStreamSession) Connect(config session.ConnectionConfig) error { return nil }
func (s *stubFileStreamSession) Disconnect() error                           { s.status = session.StatusDisconnected; return nil }
func (s *stubFileStreamSession) IsConnected() bool                           { return s.status == session.StatusConnected }
func (s *stubFileStreamSession) Write(data []byte) error                     { return nil }
func (s *stubFileStreamSession) Read() <-chan []byte                         { return nil }
func (s *stubFileStreamSession) Status() session.SessionStatus               { return s.status }
func (s *stubFileStreamSession) Close() error                                { return s.Disconnect() }
func (s *stubFileStreamSession) Resize(cols, rows int) error                 { return nil }
func (s *stubFileStreamSession) SetPendingSize(cols, rows int)               {}
func (s *stubFileStreamSession) SetOnDataCallback(func([]byte))              {}
func (s *stubFileStreamSession) SetOnBinaryCallback(func([]byte))            {}
func (s *stubFileStreamSession) SetOnStatusChangeCallback(func(session.SessionStatus)) {}
func (s *stubFileStreamSession) SetZmodemMode(bool)                          {}
func (s *stubFileStreamSession) EndZmodem([]byte)                            {}
func (s *stubFileStreamSession) IsZmodemMode() bool                          { return false }

func (s *stubFileStreamSession) ListRemote(dir string) (session.FileListResult, error) {
	return session.FileListResult{}, nil
}
func (s *stubFileStreamSession) ListLocal(dir string) (session.FileListResult, error) {
	return session.FileListResult{}, nil
}
func (s *stubFileStreamSession) ChangeRemoteDir(dir string) (session.FileListResult, error) {
	return session.FileListResult{}, nil
}
func (s *stubFileStreamSession) ChangeLocalDir(dir string) (session.FileListResult, error) {
	return session.FileListResult{}, nil
}
func (s *stubFileStreamSession) ListLocalDrives() ([]session.FileItem, error) { return nil, nil }
func (s *stubFileStreamSession) MakeDir(dir string) error                     { return nil }
func (s *stubFileStreamSession) Symlink(target, linkPath string) error        { return nil }
func (s *stubFileStreamSession) Remove(p string, recursive bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.removeErr != nil {
		return s.removeErr
	}
	s.removed = append(s.removed, p)
	delete(s.files, path.Clean(p))
	return nil
}
func (s *stubFileStreamSession) Rename(oldPath, newPath string) error         { return nil }
func (s *stubFileStreamSession) Chmod(p string, mode os.FileMode) error       { return nil }
func (s *stubFileStreamSession) LocalRemove(p string, recursive bool) error   { return nil }
func (s *stubFileStreamSession) LocalRename(oldPath, newPath string) error    { return nil }
func (s *stubFileStreamSession) LocalMkdir(dir string) error                  { return nil }
func (s *stubFileStreamSession) LocalGetContent(p string) ([]byte, error)     { return nil, nil }
func (s *stubFileStreamSession) LocalPutContent(p string, b []byte) error     { return nil }
func (s *stubFileStreamSession) LocalCopy(oldPath, newPath string) error      { return nil }
func (s *stubFileStreamSession) LocalMove(oldPath, newPath string) error      { return nil }
func (s *stubFileStreamSession) Get(remotePath, localPath string, recursive bool) (string, error) {
	return "", nil
}
func (s *stubFileStreamSession) Put(localPath, remotePath string, recursive bool) (string, error) {
	return "", nil
}
func (s *stubFileStreamSession) PutContent(remotePath string, content []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[path.Clean(remotePath)] = append([]byte(nil), content...)
	return nil
}
func (s *stubFileStreamSession) GetContent(remotePath string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.files[path.Clean(remotePath)]
	if !ok {
		return nil, os.ErrNotExist
	}
	return append([]byte(nil), b...), nil
}
func (s *stubFileStreamSession) Copy(oldPath, newPath string) error { return nil }
func (s *stubFileStreamSession) Move(oldPath, newPath string) error { return nil }
func (s *stubFileStreamSession) CancelTransfer(taskID string) error { return nil }
func (s *stubFileStreamSession) PauseTransfer(taskID string) error  { return nil }
func (s *stubFileStreamSession) ResumeTransfer(taskID string) error { return nil }

func (s *stubFileStreamSession) OpenFileReader(ctx context.Context, remotePath string) (io.ReadCloser, int64, error) {
	if s.readFactory != nil {
		return s.readFactory(ctx, remotePath)
	}
	s.mu.Lock()
	b, ok := s.files[path.Clean(remotePath)]
	s.mu.Unlock()
	if !ok {
		return nil, 0, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}

type stubWriteCloser struct {
	buf    bytes.Buffer
	onDone func([]byte) error
}

func (w *stubWriteCloser) Write(p []byte) (int, error) { return w.buf.Write(p) }
func (w *stubWriteCloser) Close() error                { return w.onDone(w.buf.Bytes()) }

func (s *stubFileStreamSession) OpenFileWriter(ctx context.Context, remotePath string, _ os.FileMode, _ int64) (io.WriteCloser, error) {
	if s.failOnPath != "" && strings.Contains(remotePath, s.failOnPath) {
		return nil, errors.New("injected write error")
	}
	if s.putDelay > 0 {
		time.Sleep(s.putDelay)
	}
	clean := path.Clean(remotePath)
	return &stubWriteCloser{
		onDone: func(b []byte) error {
			s.mu.Lock()
			s.files[clean] = append([]byte(nil), b...)
			s.mu.Unlock()
			return nil
		},
	}, nil
}

func (s *stubFileStreamSession) MkdirAll(ctx context.Context, remoteDir string) error {
	s.mu.Lock()
	s.dirs[path.Clean(remoteDir)] = true
	s.mu.Unlock()
	return nil
}

type stubFileInfo struct {
	name string
	size int64
	dir  bool
}

func (fi stubFileInfo) Name() string       { return fi.name }
func (fi stubFileInfo) Size() int64        { return fi.size }
func (fi stubFileInfo) Mode() os.FileMode  { return 0o644 }
func (fi stubFileInfo) ModTime() time.Time { return time.Now() }
func (fi stubFileInfo) IsDir() bool        { return fi.dir }
func (fi stubFileInfo) Sys() any           { return nil }

func (s *stubFileStreamSession) WalkRemoteDir(ctx context.Context, remoteRoot string, fn func(relPath string, info os.FileInfo, openReader func() (io.ReadCloser, error)) error) error {
	root := path.Clean(remoteRoot)
	base := path.Base(root)
	if err := fn(base, stubFileInfo{name: base, dir: true}, func() (io.ReadCloser, error) { return nil, nil }); err != nil {
		return err
	}
	s.mu.Lock()
	snapshot := make(map[string][]byte, len(s.files))
	for k, v := range s.files {
		snapshot[k] = v
	}
	s.mu.Unlock()
	for p, data := range snapshot {
		if !strings.HasPrefix(p, root+"/") {
			continue
		}
		rel := path.Join(base, strings.TrimPrefix(p, root+"/"))
		if dirRel := path.Dir(rel); dirRel != "." && dirRel != base {
			if err := fn(dirRel, stubFileInfo{name: path.Base(dirRel), dir: true}, func() (io.ReadCloser, error) { return nil, nil }); err != nil {
				return err
			}
		}
		d := data
		if err := fn(rel, stubFileInfo{name: path.Base(p), size: int64(len(d)), dir: false}, func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(d)), nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func waitCrossEvent(t *testing.T, ch <-chan map[string]any, taskID string) map[string]any {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev["taskId"] == taskID && ev["event"] == "complete" {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for cross transfer completion %s", taskID)
		}
	}
}

func TestCrossSessionTransfer_SingleAndMoveAndRecursive(t *testing.T) {
	sm := session.NewSessionManager()
	src := newStubStreamSession("src-1")
	dst := newStubStreamSession("dst-1")
	src.files["/src/hello.txt"] = []byte("hello-vps-a")
	src.files["/src/tree/a.txt"] = []byte("file-a")
	src.files["/src/tree/sub/b.txt"] = []byte("file-b")
	sm.Add(src)
	sm.Add(dst)

	a := &App{sessionManager: sm}
	evCh := make(chan map[string]any, 64)
	prevSink := session.TransferEventSink
	session.TransferEventSink = func(sid string, payload map[string]any) {
		if sid == "dst-1" {
			evCh <- payload
		}
	}
	t.Cleanup(func() { session.TransferEventSink = prevSink })

	// 1. Single file copy + move
	tid, err := a.SftpCrossTransfer("src-1", "/src/hello.txt", "dst-1", "/dst/hello.txt", false, true)
	if err != nil {
		t.Fatalf("SftpCrossTransfer single: %v", err)
	}
	var sawStartCross bool
	var doneEv map[string]any
	deadline := time.After(5 * time.Second)
	for doneEv == nil {
		select {
		case ev := <-evCh:
			if ev["taskId"] != tid {
				continue
			}
			if ev["event"] == "start" {
				if ev["tfType"] != "cross" || ev["srcSessionId"] != "src-1" || ev["removeSource"] != true {
					t.Fatalf("unexpected cross start payload: %+v", ev)
				}
				sawStartCross = true
			} else if ev["event"] == "complete" {
				doneEv = ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for cross transfer completion %s", tid)
		}
	}
	if !sawStartCross {
		t.Fatalf("expected start event for %s with tfType cross", tid)
	}
	if doneEv["status"] != "done" {
		t.Fatalf("expected status done, got %+v", doneEv)
	}
	if string(dst.files["/dst/hello.txt"]) != "hello-vps-a" {
		t.Fatalf("destination file mismatch: %q", dst.files["/dst/hello.txt"])
	}
	if _, stillPresent := src.files["/src/hello.txt"]; stillPresent {
		t.Fatal("move (removeSource=true) should remove source file after clean copy")
	}

	// 2. Recursive directory transfer: verify no double-nesting (/dst/tree/a.txt, NOT /dst/tree/tree/a.txt)
	tid2, err := a.SftpCrossTransfer("src-1", "/src/tree", "dst-1", "/dst/tree", true, false)
	if err != nil {
		t.Fatalf("SftpCrossTransfer dir: %v", err)
	}
	doneEv2 := waitCrossEvent(t, evCh, tid2)
	if doneEv2["status"] != "done" {
		t.Fatalf("expected recursive status done, got %+v", doneEv2)
	}
	if string(dst.files["/dst/tree/a.txt"]) != "file-a" || string(dst.files["/dst/tree/sub/b.txt"]) != "file-b" {
		t.Fatalf("recursive targets mismatch: %+v", dst.files)
	}
	if _, doubled := dst.files["/dst/tree/tree/a.txt"]; doubled {
		t.Fatal("unexpected double-nesting /dst/tree/tree/a.txt")
	}

	// 3. Partial/failed transfer must NOT remove source even if removeSource=true
	dst.failOnPath = "keepme"
	src.files["/src/keepdir/keepme.txt"] = []byte("important")
	tid3, err := a.SftpCrossTransfer("src-1", "/src/keepdir", "dst-1", "/dst/keepdir", true, true)
	if err != nil {
		t.Fatalf("SftpCrossTransfer partial fail start: %v", err)
	}
	doneEv3 := waitCrossEvent(t, evCh, tid3)
	if doneEv3["status"] != "error" {
		t.Fatalf("expected error status on write failure, got %+v", doneEv3)
	}
	if _, ok := src.files["/src/keepdir/keepme.txt"]; !ok {
		t.Fatal("source must NOT be removed when cross transfer fails")
	}

	// 4. Reject unsafe traversal paths in crossJoinRel
	for _, bad := range []string{"..", "../etc/passwd", "sub/../../escape"} {
		if _, jerr := crossJoinRel("/dst", "tree", bad); jerr == nil {
			t.Fatalf("expected crossJoinRel to reject traversal %q", bad)
		}
	}
}

type blockingCancelReader struct {
	firstReadDone chan struct{}
	closedCh      chan struct{}
	onceRead      sync.Once
	onceClose     sync.Once
}

func (r *blockingCancelReader) Read(p []byte) (int, error) {
	sigFirst := false
	r.onceRead.Do(func() { sigFirst = true })
	if sigFirst {
		copy(p, "chunk")
		close(r.firstReadDone)
		return 5, nil
	}
	<-r.closedCh
	return 0, errors.New("stream closed")
}

func (r *blockingCancelReader) Close() error {
	r.onceClose.Do(func() { close(r.closedCh) })
	return nil
}

// stubNonStreamSession implements session.Session and fileTransferSession
// WITHOUT fileStreamSession to exercise the GetContent/PutContent fallback.
type stubNonStreamSession struct {
	inner *stubFileStreamSession
}

func (s *stubNonStreamSession) ID() string                                  { return s.inner.ID() }
func (s *stubNonStreamSession) Type() string                                { return "ftp" }
func (s *stubNonStreamSession) Title() string                               { return s.inner.Title() }
func (s *stubNonStreamSession) Status() session.SessionStatus               { return s.inner.Status() }
func (s *stubNonStreamSession) Connect(cfg session.ConnectionConfig) error  { return nil }
func (s *stubNonStreamSession) Disconnect() error                           { return s.inner.Disconnect() }
func (s *stubNonStreamSession) IsConnected() bool                           { return s.inner.IsConnected() }
func (s *stubNonStreamSession) Resize(cols, rows int) error                 { return nil }
func (s *stubNonStreamSession) SetPendingSize(cols, rows int)               {}
func (s *stubNonStreamSession) Write(data []byte) error                     { return nil }
func (s *stubNonStreamSession) SetOnDataCallback(func([]byte))              {}
func (s *stubNonStreamSession) SetOnBinaryCallback(func([]byte))            {}
func (s *stubNonStreamSession) SetOnStatusChangeCallback(func(session.SessionStatus)) {}
func (s *stubNonStreamSession) SetZmodemMode(bool)                          {}
func (s *stubNonStreamSession) EndZmodem([]byte)                            {}
func (s *stubNonStreamSession) IsZmodemMode() bool                          { return false }
func (s *stubNonStreamSession) ListRemote(dir string) (session.FileListResult, error) {
	return s.inner.ListRemote(dir)
}
func (s *stubNonStreamSession) ListLocal(dir string) (session.FileListResult, error) {
	return s.inner.ListLocal(dir)
}
func (s *stubNonStreamSession) ChangeRemoteDir(dir string) (session.FileListResult, error) {
	return s.inner.ChangeRemoteDir(dir)
}
func (s *stubNonStreamSession) ChangeLocalDir(dir string) (session.FileListResult, error) {
	return s.inner.ChangeLocalDir(dir)
}
func (s *stubNonStreamSession) ListLocalDrives() ([]session.FileItem, error) {
	return s.inner.ListLocalDrives()
}
func (s *stubNonStreamSession) MakeDir(dir string) error                     { return s.inner.MakeDir(dir) }
func (s *stubNonStreamSession) Symlink(target, linkPath string) error        { return s.inner.Symlink(target, linkPath) }
func (s *stubNonStreamSession) Remove(p string, recursive bool) error       { return s.inner.Remove(p, recursive) }
func (s *stubNonStreamSession) Rename(oldPath, newPath string) error        { return s.inner.Rename(oldPath, newPath) }
func (s *stubNonStreamSession) Chmod(p string, mode os.FileMode) error      { return s.inner.Chmod(p, mode) }
func (s *stubNonStreamSession) LocalRemove(p string, recursive bool) error  { return s.inner.LocalRemove(p, recursive) }
func (s *stubNonStreamSession) LocalRename(oldPath, newPath string) error   { return s.inner.LocalRename(oldPath, newPath) }
func (s *stubNonStreamSession) LocalMkdir(dir string) error                 { return s.inner.LocalMkdir(dir) }
func (s *stubNonStreamSession) LocalGetContent(p string) ([]byte, error)    { return s.inner.LocalGetContent(p) }
func (s *stubNonStreamSession) LocalPutContent(p string, b []byte) error    { return s.inner.LocalPutContent(p, b) }
func (s *stubNonStreamSession) LocalCopy(oldPath, newPath string) error     { return s.inner.LocalCopy(oldPath, newPath) }
func (s *stubNonStreamSession) LocalMove(oldPath, newPath string) error     { return s.inner.LocalMove(oldPath, newPath) }
func (s *stubNonStreamSession) Get(remotePath, localPath string, recursive bool) (string, error) {
	return s.inner.Get(remotePath, localPath, recursive)
}
func (s *stubNonStreamSession) Put(localPath, remotePath string, recursive bool) (string, error) {
	return s.inner.Put(localPath, remotePath, recursive)
}
func (s *stubNonStreamSession) GetContent(remotePath string) ([]byte, error) {
	return s.inner.GetContent(remotePath)
}
func (s *stubNonStreamSession) PutContent(remotePath string, content []byte) error {
	return s.inner.PutContent(remotePath, content)
}
func (s *stubNonStreamSession) Copy(oldPath, newPath string) error    { return nil }
func (s *stubNonStreamSession) Move(oldPath, newPath string) error    { return nil }
func (s *stubNonStreamSession) CancelTransfer(taskID string) error    { return nil }
func (s *stubNonStreamSession) PauseTransfer(taskID string) error     { return nil }
func (s *stubNonStreamSession) ResumeTransfer(taskID string) error    { return nil }

func waitEventType(t *testing.T, ch <-chan map[string]any, taskID, eventName string) map[string]any {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev["taskId"] == taskID && ev["event"] == eventName {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s on task %s", eventName, taskID)
		}
	}
}

func TestCrossSessionTransfer_PauseResumeCancelAndFallback(t *testing.T) {
	sm := session.NewSessionManager()
	src := newStubStreamSession("p-src")
	dst := newStubStreamSession("p-dst")
	dst.putDelay = 40 * time.Millisecond
	src.files["/src/slow.bin"] = []byte("payload-12345")
	sm.Add(src)
	sm.Add(dst)

	a := &App{sessionManager: sm}
	evCh := make(chan map[string]any, 64)
	prevSink := session.TransferEventSink
	session.TransferEventSink = func(sid string, payload map[string]any) {
		evCh <- payload
	}
	t.Cleanup(func() { session.TransferEventSink = prevSink })

	// 1. Pause + Resume + Complete
	tid, err := a.SftpCrossTransfer("p-src", "/src/slow.bin", "p-dst", "/dst/slow.bin", false, false)
	if err != nil {
		t.Fatalf("start pause/resume transfer: %v", err)
	}
	if err := a.SftpPauseTransfer("p-dst", tid); err != nil {
		t.Fatalf("SftpPauseTransfer: %v", err)
	}
	waitEventType(t, evCh, tid, "paused")
	if err := a.SftpResumeTransfer("p-dst", tid); err != nil {
		t.Fatalf("SftpResumeTransfer: %v", err)
	}
	waitEventType(t, evCh, tid, "resumed")
	done := waitCrossEvent(t, evCh, tid)
	if done["status"] != "done" || string(dst.files["/dst/slow.bin"]) != "payload-12345" {
		t.Fatalf("pause/resume did not finish cleanly: %+v", done)
	}

	// 2. Cancel unblocks stalled reader via activeClosers and preserves source even with removeSource=true
	dst.putDelay = 0
	src.files["/src/stalled.bin"] = []byte("keep-on-cancel")
	br := &blockingCancelReader{
		firstReadDone: make(chan struct{}),
		closedCh:      make(chan struct{}),
	}
	src.readFactory = func(ctx context.Context, p string) (io.ReadCloser, int64, error) {
		return br, 100, nil
	}
	tidCancel, err := a.SftpCrossTransfer("p-src", "/src/stalled.bin", "p-dst", "/dst/stalled.bin", false, true)
	if err != nil {
		t.Fatalf("start cancel transfer: %v", err)
	}
	<-br.firstReadDone
	if err := a.SftpCancelTransfer("p-dst", tidCancel); err != nil {
		t.Fatalf("SftpCancelTransfer: %v", err)
	}
	cancelled := waitCrossEvent(t, evCh, tidCancel)
	if cancelled["status"] != "cancelled" {
		t.Fatalf("expected cancelled status, got %+v", cancelled)
	}
	if _, kept := src.files["/src/stalled.bin"]; !kept {
		t.Fatal("cancelled move must preserve source file")
	}

	// 3. Non-streaming fallback (GetContent/PutContent) with removeSource=true
	nsSrcInner := newStubStreamSession("ns-src")
	nsDstInner := newStubStreamSession("ns-dst")
	nsSrcInner.files["/ftp/doc.txt"] = []byte("fallback-body")
	sm.Add(&stubNonStreamSession{inner: nsSrcInner})
	sm.Add(&stubNonStreamSession{inner: nsDstInner})

	tidNS, err := a.SftpCrossTransfer("ns-src", "/ftp/doc.txt", "ns-dst", "/dst/doc.txt", false, true)
	if err != nil {
		t.Fatalf("non-streaming fallback start: %v", err)
	}
	doneNS := waitCrossEvent(t, evCh, tidNS)
	if doneNS["status"] != "done" || string(nsDstInner.files["/dst/doc.txt"]) != "fallback-body" {
		t.Fatalf("non-streaming fallback mismatch: %+v files=%+v", doneNS, nsDstInner.files)
	}
	if _, stillHere := nsSrcInner.files["/ftp/doc.txt"]; stillHere {
		t.Fatal("non-streaming move should remove source after clean transfer")
	}
}
