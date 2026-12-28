package config

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
)

// Every edit of mesh.yaml reads it, works out the new text and replaces
// it. Two at once (the app and the command line, two windows, an
// orchestrator) would each write what they read plus their own change, and
// the second would undo the first. So an edit holds a lock on
// .mesh.yaml.lock beside it, and one that finds the file changed as it's
// about to write (your editor takes no lock) starts over from the new text.

// lockWait is how long an edit waits for another to end.
const lockWait = 10 * time.Second

var meshEdits sync.Mutex // this process's edits: flock is per open file

// errMeshChanged: the file isn't what the edit read any more.
var errMeshChanged = errors.New("mesh.yaml changed as it was being edited: try again")

// meshBatch is the text of several edits that are written as one (batch),
// under meshEdits: what they read and write in place of the file.
var meshBatch *struct {
	data []byte
	have bool
}

// batch runs fn, whose edits (the ones made to run in lockedEdit) write path
// once, when all of them went well, or not at all.
func batch(path string, fn func() error) error {
	return lockedEdit(path, func() error {
		was, err := ReadMeshFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err != nil {
			was = nil
		} else if was == nil {
			was = []byte{}
		}
		meshBatch = &struct {
			data []byte
			have bool
		}{was, was != nil}
		b := meshBatch
		err = func() error {
			defer func() { meshBatch = nil }()
			return fn()
		}()
		if err != nil || bytes.Equal(b.data, was) {
			return err
		}
		return replaceMesh(path, was, b.data)
	})
}

// readEdited is ReadMeshFile for an edit under the lock.
func readEdited(path string) ([]byte, error) {
	if meshBatch == nil {
		return ReadMeshFile(path)
	}
	if !meshBatch.have {
		return nil, fs.ErrNotExist
	}
	return meshBatch.data, nil
}

// lockedEdit runs fn, which reads path, edits it and writes it with
// replaceMesh, under the lock, again while the file changes under it.
func lockedEdit(path string, fn func() error) error {
	meshEdits.Lock()
	defer meshEdits.Unlock()
	unlock, err := lockMeshFile(path)
	if err != nil {
		return err
	}
	defer unlock()
	for try := 0; ; try++ {
		if err = fn(); !errors.Is(err, errMeshChanged) || try == 20 {
			return err
		}
	}
}

func lockMeshFile(path string) (func(), error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "."+filepath.Base(path)+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return func() {}, nil // a folder that can't be written: the write says so better
	}
	switch err := sys.LockWithin(f, lockWait, 10*time.Millisecond); {
	case err == nil:
		return func() { _ = sys.Unlock(f); f.Close() }, nil
	case !errors.Is(err, sys.ErrLocked):
		return func() { f.Close() }, nil // no locks on this file system
	}
	f.Close()
	return nil, errors.New("another agentyard is editing mesh.yaml and hasn't finished: try again")
}

// replaceMesh writes out over path if it still holds was (nil: no file). It
// looks right before out takes the file's place: writing out takes a while,
// and on Windows so does waiting for an editor that has the file open, which
// may be saving it.
func replaceMesh(path string, was, out []byte) error {
	same := func() error {
		now, err := readEdited(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if (err == nil) != (was != nil) || !bytes.Equal(now, was) {
			return errMeshChanged
		}
		return nil
	}
	if meshBatch == nil {
		return writeFileAtomicIf(path, out, same)
	}
	if err := same(); err != nil {
		return err
	}
	meshBatch.data, meshBatch.have = out, true
	return nil
}

// readMesh reads the mesh file: data to edit (a missing file is an empty
// mesh), and was, for replaceMesh.
func readMesh(path string) (data, was []byte, err error) {
	was, err = readEdited(path)
	if errors.Is(err, fs.ErrNotExist) {
		return []byte("version: 1\n"), nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if was == nil {
		was = []byte{}
	}
	return was, was, nil
}
