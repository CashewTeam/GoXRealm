package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const MaxRoomCoverBytes = 10 * 1024 * 1024 // 10 MiB

var (
	ErrInvalidCoverHash  = errors.New("cover hash must be 64 lowercase hex characters")
	ErrCoverNotFound     = errors.New("cover image not found")
	ErrInvalidCoverImage = errors.New("cover image must be a valid PNG, JPEG, or WebP file")
	ErrCoverTooLarge     = errors.New("cover image exceeds 10 MB limit")
)

type coverEntry struct {
	hash        string
	ext         string
	contentType string
	size        int64
}

// CoverStore stores room cover images content-addressed by SHA-256 on disk.
type CoverStore struct {
	dir       string
	onEventFn func(level EventLevel, msg string)

	mu      sync.RWMutex
	entries map[string]coverEntry
}

func NewCoverStore(dir string, onEvent func(EventLevel, string)) (*CoverStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("cover cache dir is empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create cover cache dir: %w", err)
	}
	cs := &CoverStore{
		dir:       dir,
		onEventFn: onEvent,
		entries:   make(map[string]coverEntry),
	}
	_ = cs.scanDisk()
	return cs, nil
}

func coverContentTypeForExt(ext string) (string, string, bool) {
	switch strings.ToLower(ext) {
	case ".png":
		return ".png", "image/png", true
	case ".jpg", ".jpeg":
		return ".jpg", "image/jpeg", true
	case ".webp":
		return ".webp", "image/webp", true
	default:
		return "", "", false
	}
}

func coverExtForContentType(ct string) (string, string, bool) {
	switch strings.ToLower(strings.TrimSpace(ct)) {
	case "image/png":
		return ".png", "image/png", true
	case "image/jpeg":
		return ".jpg", "image/jpeg", true
	case "image/webp":
		return ".webp", "image/webp", true
	default:
		return "", "", false
	}
}

func (c *CoverStore) scanDisk() error {
	dirEntries, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, de := range dirEntries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		ext := filepath.Ext(name)
		normExt, ct, ok := coverContentTypeForExt(ext)
		if !ok {
			continue
		}
		hash := strings.ToLower(strings.TrimSuffix(name, ext))
		if !IsValidSHA256(hash) {
			continue
		}
		info, err := de.Info()
		if err != nil || info.Size() <= 0 {
			continue
		}
		c.entries[hash] = coverEntry{
			hash:        hash,
			ext:         normExt,
			contentType: ct,
			size:        info.Size(),
		}
	}
	return nil
}

func (c *CoverStore) filePath(e coverEntry) string {
	return filepath.Join(c.dir, e.hash+e.ext)
}

// ImportFile validates and copies a local PNG/JPEG/WebP file into the content-addressed cover store.
func (c *CoverStore) ImportFile(sourcePath string) (hash string, contentType string, size int64, err error) {
	trimmed := strings.TrimSpace(sourcePath)
	if trimmed == "" {
		return "", "", 0, ErrInvalidCoverImage
	}
	f, err := os.Open(trimmed)
	if err != nil {
		return "", "", 0, fmt.Errorf("%w: %v", ErrInvalidCoverImage, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return "", "", 0, ErrInvalidCoverImage
	}
	if info.Size() > MaxRoomCoverBytes {
		return "", "", 0, ErrCoverTooLarge
	}

	var sniff [512]byte
	n, rErr := io.ReadFull(f, sniff[:])
	if rErr != nil && !errors.Is(rErr, io.EOF) && !errors.Is(rErr, io.ErrUnexpectedEOF) {
		return "", "", 0, rErr
	}
	detected := http.DetectContentType(sniff[:n])
	normExt, ct, ok := coverExtForContentType(detected)
	if !ok {
		// Fall back to extension check for edge-case WebP/JPEG headers if needed.
		normExt, ct, ok = coverContentTypeForExt(filepath.Ext(trimmed))
		if !ok {
			return "", "", 0, fmt.Errorf("%w (detected %s)", ErrInvalidCoverImage, detected)
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", 0, err
	}

	tmp, err := os.CreateTemp(c.dir, ".cover-*.tmp")
	if err != nil {
		return "", "", 0, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(f, MaxRoomCoverBytes+1))
	if err != nil {
		return "", "", 0, err
	}
	if written > MaxRoomCoverBytes {
		return "", "", 0, ErrCoverTooLarge
	}
	if err := tmp.Close(); err != nil {
		return "", "", 0, err
	}

	hash = hex.EncodeToString(hasher.Sum(nil))
	entry := coverEntry{
		hash:        hash,
		ext:         normExt,
		contentType: ct,
		size:        written,
	}
	targetPath := c.filePath(entry)
	if err := os.Rename(tmpPath, targetPath); err != nil {
		if _, statErr := os.Stat(targetPath); statErr == nil {
			_ = os.Remove(tmpPath)
		} else {
			return "", "", 0, err
		}
	}
	cleanup = false

	c.mu.Lock()
	c.entries[hash] = entry
	c.mu.Unlock()

	if c.onEventFn != nil {
		c.onEventFn(LevelInfo, fmt.Sprintf("imported room cover %s (%s, %.1f KB)", shortHash(hash), ct, float64(written)/1024))
	}
	return hash, ct, written, nil
}

// ImportReader validates and streams an uploaded PNG/JPEG/WebP image into the content-addressed cover store.
func (c *CoverStore) ImportReader(r io.Reader, fileName string) (hash string, contentType string, size int64, err error) {
	tmp, err := os.CreateTemp(c.dir, ".cover-upload-*.tmp")
	if err != nil {
		return "", "", 0, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	var sniffBuf [512]byte
	sniffN, sniffErr := io.ReadFull(io.LimitReader(r, int64(len(sniffBuf))), sniffBuf[:])
	if sniffErr != nil && !errors.Is(sniffErr, io.EOF) && !errors.Is(sniffErr, io.ErrUnexpectedEOF) {
		return "", "", 0, sniffErr
	}
	if sniffN <= 0 {
		return "", "", 0, ErrInvalidCoverImage
	}
	detected := http.DetectContentType(sniffBuf[:sniffN])
	normExt, ct, ok := coverExtForContentType(detected)
	if !ok {
		normExt, ct, ok = coverContentTypeForExt(filepath.Ext(strings.TrimSpace(fileName)))
		if !ok {
			return "", "", 0, fmt.Errorf("%w (detected %s)", ErrInvalidCoverImage, detected)
		}
	}

	mw := io.MultiWriter(tmp, hasher)
	if _, err := mw.Write(sniffBuf[:sniffN]); err != nil {
		return "", "", 0, err
	}
	rem, err := io.Copy(mw, io.LimitReader(r, MaxRoomCoverBytes-int64(sniffN)+1))
	if err != nil {
		return "", "", 0, err
	}
	written := int64(sniffN) + rem
	if written > MaxRoomCoverBytes {
		return "", "", 0, ErrCoverTooLarge
	}
	if err := tmp.Close(); err != nil {
		return "", "", 0, err
	}

	hash = hex.EncodeToString(hasher.Sum(nil))
	entry := coverEntry{
		hash:        hash,
		ext:         normExt,
		contentType: ct,
		size:        written,
	}
	targetPath := c.filePath(entry)
	if err := os.Rename(tmpPath, targetPath); err != nil {
		if _, statErr := os.Stat(targetPath); statErr == nil {
			_ = os.Remove(tmpPath)
		} else {
			return "", "", 0, err
		}
	}
	cleanup = false

	c.mu.Lock()
	c.entries[hash] = entry
	c.mu.Unlock()

	if c.onEventFn != nil {
		c.onEventFn(LevelInfo, fmt.Sprintf("imported uploaded cover %s (%s, %.1f KB)", shortHash(hash), ct, float64(written)/1024))
	}
	return hash, ct, written, nil
}

func (c *CoverStore) Has(hash string) (contentType string, size int64, ok bool) {
	h := strings.ToLower(strings.TrimSpace(hash))
	if !IsValidSHA256(h) {
		return "", 0, false
	}
	c.mu.RLock()
	entry, exists := c.entries[h]
	c.mu.RUnlock()
	if !exists {
		return "", 0, false
	}
	if _, err := os.Stat(c.filePath(entry)); err != nil {
		return "", 0, false
	}
	return entry.contentType, entry.size, true
}

func (c *CoverStore) FilePath(hash string) (string, bool) {
	h := strings.ToLower(strings.TrimSpace(hash))
	if !IsValidSHA256(h) {
		return "", false
	}
	c.mu.RLock()
	entry, exists := c.entries[h]
	c.mu.RUnlock()
	if !exists {
		return "", false
	}
	p := c.filePath(entry)
	if _, err := os.Stat(p); err != nil {
		return "", false
	}
	return p, true
}

func (c *CoverStore) Open(hash string) (*os.File, string, int64, time.Time, error) {
	h := strings.ToLower(strings.TrimSpace(hash))
	if !IsValidSHA256(h) {
		return nil, "", 0, time.Time{}, ErrInvalidCoverHash
	}
	c.mu.RLock()
	entry, exists := c.entries[h]
	c.mu.RUnlock()
	if !exists {
		return nil, "", 0, time.Time{}, ErrCoverNotFound
	}
	f, err := os.Open(c.filePath(entry))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", 0, time.Time{}, ErrCoverNotFound
		}
		return nil, "", 0, time.Time{}, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, "", 0, time.Time{}, err
	}
	return f, entry.contentType, st.Size(), st.ModTime(), nil
}

// Stats returns the number and total byte size of cached cover images.
func (c *CoverStore) Stats() (count int, totalBytes int64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, e := range c.entries {
		count++
		totalBytes += e.size
	}
	return count, totalBytes
}

// PruneUnreferenced removes from memory and deletes from disk any cached cover image
// (including orphan files in cover_cache) whose lowercase hash is not in keepHashes.
func (c *CoverStore) PruneUnreferenced(keepHashes map[string]bool) (removed int, freedBytes int64) {
	if c == nil {
		return 0, 0
	}
	keep := make(map[string]bool, len(keepHashes))
	for k, v := range keepHashes {
		if !v {
			continue
		}
		if h := strings.ToLower(strings.TrimSpace(k)); h != "" {
			keep[h] = true
		}
	}

	c.mu.Lock()
	removedKeys := make(map[string]bool)
	for h, entry := range c.entries {
		normH := strings.ToLower(strings.TrimSpace(h))
		if keep[normH] {
			continue
		}
		delete(c.entries, h)
		removedKeys[normH] = true
		removed++

		fp := c.filePath(entry)
		if st, err := os.Stat(fp); err == nil && !st.IsDir() {
			if os.Remove(fp) == nil {
				freedBytes += st.Size()
			}
		}
	}

	if dirEntries, err := os.ReadDir(c.dir); err == nil {
		for _, de := range dirEntries {
			if de.IsDir() {
				continue
			}
			name := de.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			ext := filepath.Ext(name)
			if _, _, ok := coverContentTypeForExt(ext); !ok {
				continue
			}
			stem := strings.ToLower(strings.TrimSuffix(name, ext))
			if IsValidSHA256(stem) && keep[stem] {
				continue
			}
			fp := filepath.Join(c.dir, name)
			var sz int64
			if info, iErr := de.Info(); iErr == nil && info != nil {
				sz = info.Size()
			}
			if os.Remove(fp) == nil {
				freedBytes += sz
				if !removedKeys[stem] {
					removedKeys[stem] = true
					removed++
				}
			}
		}
	}
	c.mu.Unlock()

	if removed > 0 && c.onEventFn != nil {
		c.onEventFn(LevelInfo, fmt.Sprintf("pruned %d unreferenced room cover(s) (freed %.1f KB)",
			removed, float64(freedBytes)/1024))
	}
	return removed, freedBytes
}
