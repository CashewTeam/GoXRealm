package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidAvatarHash  = errors.New("avatar hash must be 64 lowercase hex characters")
	ErrAvatarNotFound     = errors.New("avatar not found in cache")
	ErrAvatarTooLarge     = errors.New("avatar exceeds maximum allowed file size")
	ErrAvatarHashMismatch = errors.New("uploaded data sha256 does not match hash")
)

type avatarEntry struct {
	hash       string
	size       int64
	lastAccess time.Time
}

// LocalPlainAvatarProvider allows an embedded server to serve convergent ciphertexts
// directly from the local client's plaintext VRM files without storing duplicate ciphertext blobs on disk.
type LocalPlainAvatarProvider interface {
	HasConvergentBlob(blobHash string) (cipherSize int64, ok bool)
	ReadConvergentBlob(blobHash string) (ciphertext []byte, modTime time.Time, ok bool, err error)
}

// AvatarStore caches VRM binary blobs on disk indexed by SHA-256 with LRU & TTL eviction.
type AvatarStore struct {
	dir       string
	maxFile   int64
	maxCache  int64
	inUseFn   func() map[string]struct{}
	onEventFn func(level EventLevel, msg string)

	mu            sync.Mutex
	ttl           time.Duration
	entries       map[string]*avatarEntry
	totalBytes    int64
	plainProvider LocalPlainAvatarProvider
}

func NewAvatarStore(dir string, maxFileBytes, maxCacheBytes int64, inUseFn func() map[string]struct{}, onEvent func(EventLevel, string)) (*AvatarStore, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create avatar cache dir: %w", err)
	}
	store := &AvatarStore{
		dir:       dir,
		maxFile:   maxFileBytes,
		maxCache:  maxCacheBytes,
		inUseFn:   inUseFn,
		onEventFn: onEvent,
		entries:   make(map[string]*avatarEntry),
	}
	if err := store.scanDisk(); err != nil {
		return nil, err
	}
	return store, nil
}

// IsValidSHA256 validates a 64-character lowercase hex SHA-256 string (also guards path traversal).
func IsValidSHA256(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (a *AvatarStore) scanDisk() error {
	dirEntries, err := os.ReadDir(a.dir)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, de := range dirEntries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if !strings.HasSuffix(name, ".vrm") {
			continue
		}
		hash := strings.TrimSuffix(name, ".vrm")
		if !IsValidSHA256(hash) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		a.entries[hash] = &avatarEntry{
			hash:       hash,
			size:       info.Size(),
			lastAccess: info.ModTime(),
		}
		a.totalBytes += info.Size()
	}
	return nil
}

func (a *AvatarStore) filePath(hash string) string {
	return filepath.Join(a.dir, hash+".vrm")
}

func (a *AvatarStore) SetTTL(ttl time.Duration) {
	a.mu.Lock()
	a.ttl = ttl
	a.mu.Unlock()
}

func (a *AvatarStore) SetPlainProvider(p LocalPlainAvatarProvider) {
	a.mu.Lock()
	a.plainProvider = p
	a.mu.Unlock()
}

// PurgeCoveredByPlainProvider removes any disk ciphertext blobs that are already
// served on demand by the attached LocalPlainAvatarProvider, eliminating duplicate storage.
func (a *AvatarStore) PurgeCoveredByPlainProvider() int {
	a.mu.Lock()
	provider := a.plainProvider
	if provider == nil {
		a.mu.Unlock()
		return 0
	}
	var covered []string
	for hash := range a.entries {
		if _, ok := provider.HasConvergentBlob(hash); ok {
			covered = append(covered, hash)
		}
	}
	removed := 0
	for _, hash := range covered {
		if entry, ok := a.entries[hash]; ok {
			_ = os.Remove(a.filePath(hash))
			delete(a.entries, hash)
			a.totalBytes -= entry.size
			removed++
		}
	}
	if a.totalBytes < 0 {
		a.totalBytes = 0
	}
	a.mu.Unlock()
	return removed
}

// RemoveCachedBlob deletes a specific cached blob from disk/index if present (e.g. when local plaintext supersedes it).
func (a *AvatarStore) RemoveCachedBlob(hash string) bool {
	hash = strings.ToLower(strings.TrimSpace(hash))
	if !IsValidSHA256(hash) {
		return false
	}
	a.mu.Lock()
	entry, ok := a.entries[hash]
	if ok {
		_ = os.Remove(a.filePath(hash))
		delete(a.entries, hash)
		a.totalBytes -= entry.size
		if a.totalBytes < 0 {
			a.totalBytes = 0
		}
	}
	a.mu.Unlock()
	return ok
}

func (a *AvatarStore) Has(hash string) (int64, bool) {
	if !IsValidSHA256(hash) {
		return 0, false
	}
	a.mu.Lock()
	provider := a.plainProvider
	a.mu.Unlock()
	if provider != nil {
		if sz, ok := provider.HasConvergentBlob(hash); ok {
			return sz, true
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.entries[hash]
	if !ok {
		return 0, false
	}
	path := a.filePath(hash)
	if _, err := os.Stat(path); err != nil {
		a.totalBytes -= entry.size
		delete(a.entries, hash)
		return 0, false
	}
	now := time.Now()
	if now.Sub(entry.lastAccess) > time.Minute {
		_ = os.Chtimes(path, now, now)
	}
	entry.lastAccess = now
	return entry.size, true
}

// OpenReadSeeker returns a seekable stream (and optional Closer) for HTTP serving,
// checking LocalPlainAvatarProvider first before falling back to cached disk blobs.
func (a *AvatarStore) OpenReadSeeker(hash string) (io.ReadSeeker, io.Closer, int64, time.Time, error) {
	if !IsValidSHA256(hash) {
		return nil, nil, 0, time.Time{}, ErrInvalidAvatarHash
	}
	a.mu.Lock()
	provider := a.plainProvider
	a.mu.Unlock()
	if provider != nil {
		ct, modTime, ok, err := provider.ReadConvergentBlob(hash)
		if ok {
			if err != nil {
				return nil, nil, 0, time.Time{}, err
			}
			return bytes.NewReader(ct), nil, int64(len(ct)), modTime, nil
		}
	}
	f, sz, modTime, err := a.Open(hash)
	if err != nil {
		return nil, nil, 0, time.Time{}, err
	}
	return f, f, sz, modTime, nil
}

// Open returns an open read-only file handle and its size for streaming over HTTP.
func (a *AvatarStore) Open(hash string) (*os.File, int64, time.Time, error) {
	if !IsValidSHA256(hash) {
		return nil, 0, time.Time{}, ErrInvalidAvatarHash
	}
	a.mu.Lock()
	entry, ok := a.entries[hash]
	var touchDisk bool
	now := time.Now()
	if ok {
		if now.Sub(entry.lastAccess) > time.Minute {
			touchDisk = true
		}
		entry.lastAccess = now
	}
	a.mu.Unlock()

	if !ok {
		return nil, 0, time.Time{}, ErrAvatarNotFound
	}
	path := a.filePath(hash)
	if touchDisk {
		_ = os.Chtimes(path, now, now)
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			a.mu.Lock()
			if e, exists := a.entries[hash]; exists {
				a.totalBytes -= e.size
				delete(a.entries, hash)
			}
			a.mu.Unlock()
			return nil, 0, time.Time{}, ErrAvatarNotFound
		}
		return nil, 0, time.Time{}, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, time.Time{}, err
	}
	return f, info.Size(), info.ModTime(), nil
}

// Put streams a VRM payload to disk, verifies its SHA-256 and max size, and enforces LRU cache limits.
func (a *AvatarStore) Put(hash string, r io.Reader) (created bool, size int64, err error) {
	if !IsValidSHA256(hash) {
		return false, 0, ErrInvalidAvatarHash
	}
	if existingSize, ok := a.Has(hash); ok {
		return false, existingSize, nil
	}

	tmpFile, err := os.CreateTemp(a.dir, ".upload-*.tmp")
	if err != nil {
		return false, 0, err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(r, a.maxFile+1)
	written, err := io.Copy(io.MultiWriter(tmpFile, hasher), limited)
	if err != nil {
		return false, 0, err
	}
	if written > a.maxFile {
		return false, 0, ErrAvatarTooLarge
	}
	if err := tmpFile.Close(); err != nil {
		return false, 0, err
	}

	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if actualHash != hash {
		return false, 0, ErrAvatarHashMismatch
	}

	targetPath := a.filePath(hash)
	if err := os.Rename(tmpPath, targetPath); err != nil {
		// On Windows, if a concurrent upload just placed the exact same hash file, treat as dedup hit.
		if _, statErr := os.Stat(targetPath); statErr == nil {
			_ = os.Remove(tmpPath)
			cleanupTmp = false
			a.mu.Lock()
			if e, ok := a.entries[hash]; ok {
				e.lastAccess = time.Now()
				s := e.size
				a.mu.Unlock()
				return false, s, nil
			}
			a.mu.Unlock()
			return false, written, nil
		}
		return false, 0, err
	}
	cleanupTmp = false

	a.mu.Lock()
	if _, exists := a.entries[hash]; !exists {
		a.entries[hash] = &avatarEntry{
			hash:       hash,
			size:       written,
			lastAccess: time.Now(),
		}
		a.totalBytes += written
	}
	evicted := a.evictLocked(hash)
	a.mu.Unlock()

	if a.onEventFn != nil {
		a.onEventFn(LevelInfo, fmt.Sprintf("cached avatar %s (%.2f MB)", hash[:12], float64(written)/(1024*1024)))
		for _, eh := range evicted {
			a.onEventFn(LevelDebug, fmt.Sprintf("evicted LRU avatar %s", eh[:12]))
		}
	}
	return true, written, nil
}

func (a *AvatarStore) Stats() (count int, totalBytes int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.entries), a.totalBytes
}

// PruneExpired removes cached avatar files not accessed within ttl that are not currently in use.
func (a *AvatarStore) PruneExpired() (removed int, freedBytes int64) {
	a.mu.Lock()
	ttl := a.ttl
	if ttl <= 0 {
		a.mu.Unlock()
		return 0, 0
	}
	var inUse map[string]struct{}
	if a.inUseFn != nil {
		inUse = a.inUseFn()
	}
	now := time.Now()
	for hash, e := range a.entries {
		if _, used := inUse[hash]; used {
			continue
		}
		if now.Sub(e.lastAccess) > ttl {
			_ = os.Remove(a.filePath(hash))
			delete(a.entries, hash)
			a.totalBytes -= e.size
			removed++
			freedBytes += e.size
		}
	}
	if a.totalBytes < 0 {
		a.totalBytes = 0
	}
	a.mu.Unlock()

	if removed > 0 && a.onEventFn != nil {
		a.onEventFn(LevelInfo, fmt.Sprintf("pruned %d expired cached avatars (freed %.2f MB)", removed, float64(freedBytes)/(1024*1024)))
	}
	return removed, freedBytes
}

// PurgeUnused deletes all cached avatar files not currently worn by any online player.
func (a *AvatarStore) PurgeUnused() (removed int, freedBytes int64) {
	a.mu.Lock()
	var inUse map[string]struct{}
	if a.inUseFn != nil {
		inUse = a.inUseFn()
	}
	for hash, e := range a.entries {
		if _, used := inUse[hash]; used {
			continue
		}
		_ = os.Remove(a.filePath(hash))
		delete(a.entries, hash)
		a.totalBytes -= e.size
		removed++
		freedBytes += e.size
	}
	if a.totalBytes < 0 {
		a.totalBytes = 0
	}
	a.mu.Unlock()

	if removed > 0 && a.onEventFn != nil {
		a.onEventFn(LevelInfo, fmt.Sprintf("purged %d unused cached avatars (freed %.2f MB)", removed, float64(freedBytes)/(1024*1024)))
	}
	return removed, freedBytes
}

func (a *AvatarStore) evictLocked(protectHash string) []string {
	if a.totalBytes <= a.maxCache {
		return nil
	}
	var inUse map[string]struct{}
	if a.inUseFn != nil {
		inUse = a.inUseFn()
	}

	candidates := make([]*avatarEntry, 0, len(a.entries))
	for _, e := range a.entries {
		if e.hash == protectHash {
			continue
		}
		if _, used := inUse[e.hash]; used {
			continue
		}
		candidates = append(candidates, e)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].lastAccess.Before(candidates[j].lastAccess)
	})

	var evicted []string
	for _, c := range candidates {
		if a.totalBytes <= a.maxCache {
			break
		}
		_ = os.Remove(a.filePath(c.hash))
		delete(a.entries, c.hash)
		a.totalBytes -= c.size
		evicted = append(evicted, c.hash)
	}
	return evicted
}
