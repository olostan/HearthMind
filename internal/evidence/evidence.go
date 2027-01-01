// Package evidence owns the filesystem side of the evidence library: safe
// relative keys, verified copies and atomic publication (I-1).
package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// ErrHashMismatch means the bytes do not match the expected digest.
var ErrHashMismatch = errors.New("content hash mismatch")

// ErrUnavailable means the volume or object cannot currently be read.
var ErrUnavailable = errors.New("evidence unavailable")

// marker must exist at a volume root. Without it an unmounted disk would look
// like an empty directory and receive writes or "complete" deletions.
const marker = ".hearthmind-volume"

// Store maps volume names to directories.
type Store struct{ volumes map[string]string }

// New returns a store over the given volume name → directory map.
func New(volumes map[string]string) *Store { return &Store{volumes: volumes} }

// Init creates a volume root and its marker. Only setup calls this.
func (s *Store) Init(volume string) error {
	root, ok := s.volumes[volume]
	if !ok {
		return fmt.Errorf("%w: unknown volume %q", ErrUnavailable, volume)
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	return WriteFile(filepath.Join(root, marker), []byte(volume+"\n"), 0o440)
}

// Check reports whether the volume is mounted and initialised.
func (s *Store) Check(volume string) error {
	root, ok := s.volumes[volume]
	if !ok {
		return fmt.Errorf("%w: unknown volume %q", ErrUnavailable, volume)
	}
	b, err := os.ReadFile(filepath.Join(root, marker))
	if err != nil || strings.TrimSpace(string(b)) != volume {
		return fmt.Errorf("%w: volume %q is not mounted or not initialised", ErrUnavailable, volume)
	}
	return nil
}

// Path resolves a logical address, refusing anything that could escape.
func (s *Store) Path(volume, key string) (string, error) {
	if err := s.Check(volume); err != nil {
		return "", err
	}
	if key == "" || key == "." || key == ".." || path.IsAbs(key) || path.Clean(key) != key ||
		strings.HasPrefix(key, "../") || strings.ContainsAny(key, "\\\x00") {
		return "", fmt.Errorf("unsafe object key %q", key)
	}
	return filepath.Join(s.volumes[volume], filepath.FromSlash(key)), nil
}

// Put copies r into the volume, verifies wantSHA (if non-empty), flushes and
// atomically publishes it read-only. An identical existing object is reused; a
// different one is never overwritten.
func (s *Store) Put(volume, key string, r io.Reader, wantSHA string) (string, int64, error) {
	dst, err := s.Path(volume, key)
	if err != nil {
		return "", 0, err
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	tmp, err := os.CreateTemp(dir, ".staging-*")
	if err != nil {
		return "", 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer os.Remove(tmp.Name()) // the published name is a separate link
	defer tmp.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), r)
	if err != nil {
		return "", 0, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if wantSHA != "" && sum != wantSHA {
		return "", 0, ErrHashMismatch
	}
	if err := tmp.Chmod(0o440); err != nil {
		return "", 0, err
	}
	if err := tmp.Sync(); err != nil {
		return "", 0, err
	}
	// Link instead of rename: it fails if the name exists.
	if err := os.Link(tmp.Name(), dst); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", 0, err
		}
		have, err := Sum(dst)
		if err != nil {
			return "", 0, err
		}
		if have != sum {
			return "", 0, fmt.Errorf("%w: %s already holds other content", ErrHashMismatch, key)
		}
	}
	return sum, n, SyncDir(dir)
}

// Open returns a readable handle on an object.
func (s *Store) Open(volume, key string) (*os.File, error) {
	p, err := s.Path(volume, key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return f, nil
}

// Remove deletes an object. A missing object on a present volume is success.
func (s *Store) Remove(volume, key string) error {
	p, err := s.Path(volume, key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Free reports free and total bytes of a volume.
func (s *Store) Free(volume string) (free, total uint64, err error) {
	if err := s.Check(volume); err != nil {
		return 0, 0, err
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.volumes[volume], &st); err != nil {
		return 0, 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), nil
}

// Sum hashes a file.
func Sum(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// SyncDir flushes a directory entry to disk.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// WriteFile atomically replaces a small metadata file.
func WriteFile(p string, b []byte, mode os.FileMode) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(b); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return err
	}
	return SyncDir(dir)
}
