// Package storage keeps uploaded files on the local filesystem. Callers
// address files by key (a relative, slash-separated path); the database
// stores only keys and metadata.
package storage

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

var (
	// ErrInvalidKey is returned for keys that are not safe relative paths.
	ErrInvalidKey = errors.New("invalid storage key")
	// ErrNotFound is returned when no file exists for a key.
	ErrNotFound = errors.New("file not found")
)

// Local stores files below one directory. All access goes through an
// os.Root, so a key can never reach outside that directory, even through
// symbolic links.
type Local struct {
	root *os.Root
}

// OpenLocal creates dir if needed and opens it as the storage root.
func OpenLocal(dir string) (*Local, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create storage root: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open storage root: %w", err)
	}
	return &Local{root: root}, nil
}

// Close releases the storage root.
func (l *Local) Close() error { return l.root.Close() }

// ValidKey reports whether key is a clean relative path whose segments
// contain only letters, digits, '.', '_' and '-' and do not start with a dot.
func ValidKey(key string) bool {
	if key == "" || len(key) > 255 || path.Clean(key) != key || path.IsAbs(key) {
		return false
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg[0] == '.' {
			return false
		}
		for _, c := range seg {
			ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
			if !ok {
				return false
			}
		}
	}
	return true
}

// Put writes r to key, replacing any existing file. The data is written
// to a temporary file first and renamed into place, so readers never see
// a partial file. It returns the number of bytes written.
func (l *Local) Put(key string, r io.Reader) (int64, error) {
	if !ValidKey(key) {
		return 0, ErrInvalidKey
	}
	if dir := path.Dir(key); dir != "." {
		if err := l.root.MkdirAll(dir, 0o750); err != nil {
			return 0, fmt.Errorf("create directory: %w", err)
		}
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return 0, err
	}
	tmp := path.Join(path.Dir(key), ".tmp-"+hex.EncodeToString(suffix))
	f, err := l.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return 0, fmt.Errorf("create file: %w", err)
	}
	n, err := io.Copy(f, r)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = l.root.Remove(tmp)
		return 0, fmt.Errorf("write file: %w", err)
	}
	if err := l.root.Rename(tmp, key); err != nil {
		_ = l.root.Remove(tmp)
		return 0, fmt.Errorf("store file: %w", err)
	}
	return n, nil
}

// Open returns the file stored under key. The caller must close it.
func (l *Local) Open(key string) (io.ReadSeekCloser, error) {
	if !ValidKey(key) {
		return nil, ErrInvalidKey
	}
	f, err := l.root.Open(key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Delete removes the file stored under key. Deleting a missing file is not
// an error.
func (l *Local) Delete(key string) error {
	if !ValidKey(key) {
		return ErrInvalidKey
	}
	if err := l.root.Remove(key); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete file: %w", err)
	}
	return nil
}

// Object describes a stored file.
type Object struct {
	// Key is the file's storage key, or for an abandoned temporary file
	// its path below the root.
	Key     string
	ModTime time.Time
	// Temp marks a temporary file left behind by an interrupted Put.
	Temp bool
}

// List returns every file below the directory prefix (a valid key), in
// lexical order. A missing directory yields no files.
func (l *Local) List(prefix string) ([]Object, error) {
	if !ValidKey(prefix) {
		return nil, ErrInvalidKey
	}
	var out []Object
	err := fs.WalkDir(l.root.FS(), prefix, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == prefix {
				return fs.SkipAll
			}
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		obj := Object{Key: p, ModTime: info.ModTime()}
		if strings.HasPrefix(d.Name(), ".tmp-") {
			obj.Temp = true
		} else if !ValidKey(p) {
			return nil // not created by Put; leave it alone
		}
		out = append(out, obj)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", prefix, err)
	}
	return out, nil
}

// DeleteObject removes a file returned by List, including abandoned
// temporary files, which Delete refuses because their names are not
// valid keys.
func (l *Local) DeleteObject(o Object) error {
	if !o.Temp {
		return l.Delete(o.Key)
	}
	dir, name := path.Split(o.Key)
	if !strings.HasPrefix(name, ".tmp-") || (dir != "" && !ValidKey(strings.TrimSuffix(dir, "/"))) {
		return ErrInvalidKey
	}
	if err := l.root.Remove(o.Key); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete file: %w", err)
	}
	return nil
}
