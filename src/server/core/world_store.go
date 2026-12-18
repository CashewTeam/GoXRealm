package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	vrmcrypto "vrmlanserver/src/shared/crypto"
)

const (
	WorldAssetFormatChunked = "vrmchnk1"
	DefaultMaxWorldBytes    = int64(2) * 1024 * 1024 * 1024 // 2 GiB
)

var (
	ErrUSDWorldDisabled     = errors.New("USD worlds are only supported on standalone server")
	ErrUSDWorldLocked       = errors.New("USD worlds are locked and can only be managed on standalone server")
	ErrInvalidWorldHash     = errors.New("world asset hash must be 64 lowercase hex characters")
	ErrWorldAssetNotFound   = errors.New("world asset not found")
	ErrInvalidUSDZFile      = errors.New("world file must be an existing .usdz/.usd/.bundle/.glb file")
	ErrWorldAssetTooLarge   = errors.New("world asset exceeds maximum allowed file size")
)

// WorldAssetMeta describes a cached, convergent-encrypted USDZ or PICO AssetBundle world blob on disk.
type WorldAssetMeta struct {
	BlobHash    string    `json:"blobHash"`
	PlainHash   string    `json:"plainHash"`
	PlainSize   int64     `json:"plainSize"`
	CipherSize  int64     `json:"cipherSize"`
	FileName    string    `json:"fileName"`
	AssetKind   string    `json:"assetKind,omitempty"`
	BundleScene string    `json:"bundleScene,omitempty"`
	SourcePath  string    `json:"sourcePath,omitempty"`
	SourceSize  int64     `json:"sourceSize,omitempty"`
	SourceMod   int64     `json:"sourceModUnixNano,omitempty"`
	Format      string    `json:"format"`
	ChunkSize   uint32    `json:"chunkSize"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type worldStoreIndexFile struct {
	Version  int                       `json:"version"`
	Assets   map[string]WorldAssetMeta `json:"assets"`
	BySource map[string]string         `json:"bySource"`
}

// WorldStore indexes local USDZ files into convergent chunked AES-256-GCM blobs (VRMCHNK1) on disk
// and streams them directly from *os.File handles for zero full-file RAM buffering.
type WorldStore struct {
	dir       string
	maxBytes  int64
	onEventFn func(level EventLevel, msg string)

	indexMu  sync.Mutex // serializes disk encryption/indexing without blocking HTTP reads
	mu       sync.RWMutex
	assets   map[string]WorldAssetMeta // blobHash -> meta
	bySource map[string]string         // normalized sourcePath -> blobHash
}

func NewWorldStore(dir string, maxWorldBytes int64, onEvent func(EventLevel, string)) (*WorldStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("world cache dir is empty")
	}
	if maxWorldBytes <= 0 {
		maxWorldBytes = DefaultMaxWorldBytes
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create world cache dir: %w", err)
	}
	ws := &WorldStore{
		dir:       dir,
		maxBytes:  maxWorldBytes,
		onEventFn: onEvent,
		assets:    make(map[string]WorldAssetMeta),
		bySource:  make(map[string]string),
	}
	ws.loadIndex()
	return ws, nil
}

func (w *WorldStore) indexPath() string {
	return filepath.Join(w.dir, "index.json")
}

func (w *WorldStore) blobPath(blobHash string) string {
	return filepath.Join(w.dir, blobHash+".vrmw")
}

func normalizeSourceKey(path string) string {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	return cleaned
}

func isAllowedUSDExtension(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".usdz", ".usd", ".usdc", ".usda", ".bundle", ".glb", ".gltf":
		return true
	default:
		return false
	}
}

func (w *WorldStore) loadIndex() {
	raw, err := os.ReadFile(w.indexPath())
	if err != nil {
		return
	}
	var idx worldStoreIndexFile
	if err := json.Unmarshal(raw, &idx); err != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for hash, meta := range idx.Assets {
		h := strings.ToLower(strings.TrimSpace(hash))
		if !IsValidSHA256(h) || !IsValidSHA256(meta.PlainHash) {
			continue
		}
		st, err := os.Stat(w.blobPath(h))
		if err != nil || st.IsDir() || st.Size() != meta.CipherSize {
			continue
		}
		meta.BlobHash = h
		if meta.Format == "" {
			meta.Format = WorldAssetFormatChunked
		}
		if meta.ChunkSize == 0 {
			meta.ChunkSize = vrmcrypto.DefaultChunkSize
		}
		if strings.TrimSpace(meta.AssetKind) == "" {
			if IsGLBFile(meta.FileName) {
				meta.AssetKind = WorldAssetKindGLB
			} else if strings.HasSuffix(strings.ToLower(strings.TrimSpace(meta.FileName)), ".bundle") {
				meta.AssetKind = WorldAssetKindBundle
			} else {
				meta.AssetKind = WorldAssetKindUSDZ
			}
		}
		w.assets[h] = meta
	}
	for src, hash := range idx.BySource {
		h := strings.ToLower(strings.TrimSpace(hash))
		if _, ok := w.assets[h]; ok && strings.TrimSpace(src) != "" {
			w.bySource[src] = h
		}
	}
}

func (w *WorldStore) saveIndexLocked() error {
	idx := worldStoreIndexFile{
		Version:  1,
		Assets:   make(map[string]WorldAssetMeta, len(w.assets)),
		BySource: make(map[string]string, len(w.bySource)),
	}
	for k, v := range w.assets {
		idx.Assets[k] = v
	}
	for k, v := range w.bySource {
		idx.BySource[k] = v
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(w.dir, ".index-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	target := w.indexPath()
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(target)
		if err2 := os.Rename(tmpPath, target); err2 != nil {
			_ = os.Remove(tmpPath)
			return err2
		}
	}
	return nil
}

// IndexLocalUSDZ ensures sourcePath is encrypted on disk in VRMCHNK1 convergent chunked format.
// Uses (path, size, mtime) fast-path so restarts with unchanged 179MB+ USDZ files complete immediately.
func (w *WorldStore) IndexLocalUSDZ(sourcePath string) (WorldAssetMeta, error) {
	trimmed := strings.TrimSpace(sourcePath)
	if trimmed == "" || !isAllowedUSDExtension(trimmed) {
		return WorldAssetMeta{}, ErrInvalidUSDZFile
	}
	normPath := normalizeSourceKey(trimmed)
	info, err := os.Stat(normPath)
	if err != nil || info.IsDir() {
		return WorldAssetMeta{}, fmt.Errorf("%w: %s", ErrInvalidUSDZFile, trimmed)
	}
	if info.Size() <= 0 {
		return WorldAssetMeta{}, fmt.Errorf("%w: empty file", ErrInvalidUSDZFile)
	}
	if info.Size() > w.maxBytes {
		return WorldAssetMeta{}, fmt.Errorf("%w: %d > %d", ErrWorldAssetTooLarge, info.Size(), w.maxBytes)
	}

	// Fast-path check without blocking concurrent indexers.
	if meta, ok := w.lookupFreshSource(normPath, info.Size(), info.ModTime().UnixNano()); ok {
		return meta, nil
	}

	w.indexMu.Lock()
	defer w.indexMu.Unlock()

	// Re-check after acquiring indexMu in case another goroutine just indexed the same file.
	if meta, ok := w.lookupFreshSource(normPath, info.Size(), info.ModTime().UnixNano()); ok {
		return meta, nil
	}

	plainSum, plainSize, err := vrmcrypto.ComputeFileSHA256(normPath)
	if err != nil {
		return WorldAssetMeta{}, fmt.Errorf("hash world file: %w", err)
	}
	plainHashHex := hex.EncodeToString(plainSum[:])

	assetKind := WorldAssetKindUSDZ
	bundleScene := ""
	if IsGLBFile(normPath) {
		assetKind = WorldAssetKindGLB
	} else if IsSpatialBundleFile(normPath) {
		assetKind = WorldAssetKindBundle
		if scenes, sErr := InspectBundleScenes(normPath); sErr == nil && len(scenes) > 0 {
			bundleScene = strings.TrimSpace(scenes[0])
		}
		if bundleScene == "" {
			stem := strings.TrimSuffix(filepath.Base(normPath), filepath.Ext(normPath))
			bundleScene = strings.TrimSpace(stem)
		}
	}

	// Check if another source path already encrypted the exact same plaintext content.
	w.mu.RLock()
	for _, existing := range w.assets {
		if existing.PlainHash == plainHashHex && existing.PlainSize == plainSize {
			if st, statErr := os.Stat(w.blobPath(existing.BlobHash)); statErr == nil && st.Size() == existing.CipherSize {
				w.mu.RUnlock()
				updated := existing
				updated.FileName = filepath.Base(normPath)
				updated.AssetKind = assetKind
				updated.BundleScene = bundleScene
				updated.SourcePath = normPath
				updated.SourceSize = info.Size()
				updated.SourceMod = info.ModTime().UnixNano()
				updated.UpdatedAt = time.Now()
				w.mu.Lock()
				w.assets[updated.BlobHash] = updated
				w.bySource[normPath] = updated.BlobHash
				_ = w.saveIndexLocked()
				w.mu.Unlock()
				return updated, nil
			}
		}
	}
	w.mu.RUnlock()

	// Stream-encrypt source file to temp file in cache dir with 1 MiB chunk buffer.
	src, err := os.Open(normPath)
	if err != nil {
		return WorldAssetMeta{}, err
	}
	defer src.Close()

	tmp, err := os.CreateTemp(w.dir, ".world-*.tmp")
	if err != nil {
		return WorldAssetMeta{}, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	blobHashHex, cipherSize, err := vrmcrypto.EncryptStreamConvergent(src, plainSize, plainSum, tmp, vrmcrypto.DefaultChunkSize)
	if err != nil {
		return WorldAssetMeta{}, fmt.Errorf("encrypt world file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return WorldAssetMeta{}, err
	}

	targetPath := w.blobPath(blobHashHex)
	if err := os.Rename(tmpPath, targetPath); err != nil {
		if st, statErr := os.Stat(targetPath); statErr == nil && st.Size() == cipherSize {
			_ = os.Remove(tmpPath)
		} else {
			_ = os.Remove(targetPath)
			if err2 := os.Rename(tmpPath, targetPath); err2 != nil {
				return WorldAssetMeta{}, err2
			}
		}
	}
	cleanup = false

	meta := WorldAssetMeta{
		BlobHash:    blobHashHex,
		PlainHash:   plainHashHex,
		PlainSize:   plainSize,
		CipherSize:  cipherSize,
		FileName:    filepath.Base(normPath),
		AssetKind:   assetKind,
		BundleScene: bundleScene,
		SourcePath:  normPath,
		SourceSize:  info.Size(),
		SourceMod:   info.ModTime().UnixNano(),
		Format:      WorldAssetFormatChunked,
		ChunkSize:   vrmcrypto.DefaultChunkSize,
		UpdatedAt:   time.Now(),
	}

	w.mu.Lock()
	w.assets[blobHashHex] = meta
	w.bySource[normPath] = blobHashHex
	_ = w.saveIndexLocked()
	w.mu.Unlock()

	if w.onEventFn != nil {
		sceneTag := ""
		if assetKind == WorldAssetKindBundle && bundleScene != "" {
			sceneTag = fmt.Sprintf(" scene=%q", bundleScene)
		}
		w.onEventFn(LevelInfo, fmt.Sprintf("indexed world asset %q kind=%s%s hash=%s (%.2f MB -> %.2f MB encrypted)",
			meta.FileName, assetKind, sceneTag, shortHash(blobHashHex), float64(plainSize)/(1024*1024), float64(cipherSize)/(1024*1024)))
	}
	return meta, nil
}

func (w *WorldStore) lookupFreshSource(normPath string, size int64, modNano int64) (WorldAssetMeta, bool) {
	w.mu.RLock()
	hash, ok := w.bySource[normPath]
	if !ok {
		w.mu.RUnlock()
		return WorldAssetMeta{}, false
	}
	meta, exists := w.assets[hash]
	w.mu.RUnlock()
	if !exists || meta.SourceSize != size || meta.SourceMod != modNano {
		return WorldAssetMeta{}, false
	}
	st, err := os.Stat(w.blobPath(hash))
	if err != nil || st.IsDir() || st.Size() != meta.CipherSize {
		return WorldAssetMeta{}, false
	}
	return meta, true
}

func (w *WorldStore) GetMeta(blobHash string) (WorldAssetMeta, bool) {
	h := strings.ToLower(strings.TrimSpace(blobHash))
	if !IsValidSHA256(h) {
		return WorldAssetMeta{}, false
	}
	w.mu.RLock()
	meta, ok := w.assets[h]
	w.mu.RUnlock()
	if !ok {
		return WorldAssetMeta{}, false
	}
	st, err := os.Stat(w.blobPath(h))
	if err != nil || st.IsDir() || st.Size() != meta.CipherSize {
		return WorldAssetMeta{}, false
	}
	return meta, true
}

// Open returns an open read-only *os.File for disk-backed streaming HTTP serving (http.ServeContent).
func (w *WorldStore) Open(blobHash string) (*os.File, WorldAssetMeta, time.Time, error) {
	h := strings.ToLower(strings.TrimSpace(blobHash))
	if !IsValidSHA256(h) {
		return nil, WorldAssetMeta{}, time.Time{}, ErrInvalidWorldHash
	}
	w.mu.RLock()
	meta, ok := w.assets[h]
	w.mu.RUnlock()
	if !ok {
		return nil, WorldAssetMeta{}, time.Time{}, ErrWorldAssetNotFound
	}
	f, err := os.Open(w.blobPath(h))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, WorldAssetMeta{}, time.Time{}, ErrWorldAssetNotFound
		}
		return nil, WorldAssetMeta{}, time.Time{}, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, WorldAssetMeta{}, time.Time{}, err
	}
	return f, meta, st.ModTime(), nil
}

// PlainHashBytes decodes meta.PlainHash into a 32-byte SHA-256 array.
func (m WorldAssetMeta) PlainHashBytes() ([sha256.Size]byte, error) {
	var out [sha256.Size]byte
	b, err := hex.DecodeString(m.PlainHash)
	if err != nil || len(b) != sha256.Size {
		return out, errors.New("invalid world plainHash")
	}
	copy(out[:], b)
	return out, nil
}

func (w *WorldStore) Stats() (count int, totalBytes int64) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	for _, m := range w.assets {
		count++
		totalBytes += m.CipherSize
	}
	return count, totalBytes
}

// PruneUnreferenced removes from memory and deletes from disk any cached .vrmw / .meta.json world blobs
// (and bySource mappings, plus any orphan cache files on disk) whose lowercase hash is not in keepHashes.
func (w *WorldStore) PruneUnreferenced(keepHashes map[string]bool) (removed int, freedBytes int64) {
	if w == nil {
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

	w.indexMu.Lock()
	defer w.indexMu.Unlock()

	w.mu.Lock()
	removedKeys := make(map[string]bool)
	indexDirty := false

	for h := range w.assets {
		normH := strings.ToLower(strings.TrimSpace(h))
		if keep[normH] {
			continue
		}
		delete(w.assets, h)
		indexDirty = true
		removedKeys[normH] = true
		removed++

		blobFile := w.blobPath(normH)
		if st, err := os.Stat(blobFile); err == nil && !st.IsDir() {
			if os.Remove(blobFile) == nil {
				freedBytes += st.Size()
			}
		}
		metaFile := filepath.Join(w.dir, normH+".meta.json")
		if st, err := os.Stat(metaFile); err == nil && !st.IsDir() {
			if os.Remove(metaFile) == nil {
				freedBytes += st.Size()
			}
		}
	}

	for src, h := range w.bySource {
		normH := strings.ToLower(strings.TrimSpace(h))
		if _, ok := w.assets[normH]; !ok || !keep[normH] {
			delete(w.bySource, src)
			indexDirty = true
		}
	}

	if dirEntries, err := os.ReadDir(w.dir); err == nil {
		for _, de := range dirEntries {
			if de.IsDir() {
				continue
			}
			name := de.Name()
			if strings.HasPrefix(name, ".") || strings.EqualFold(name, "index.json") {
				continue
			}
			lower := strings.ToLower(name)
			var h string
			switch {
			case strings.HasSuffix(lower, ".vrmw"):
				h = strings.TrimSuffix(lower, ".vrmw")
			case strings.HasSuffix(lower, ".meta.json"):
				h = strings.TrimSuffix(lower, ".meta.json")
			default:
				continue
			}
			if keep[h] {
				continue
			}
			fp := filepath.Join(w.dir, name)
			var sz int64
			if info, iErr := de.Info(); iErr == nil && info != nil {
				sz = info.Size()
			}
			if os.Remove(fp) == nil {
				freedBytes += sz
				if !removedKeys[h] {
					removedKeys[h] = true
					removed++
				}
			}
		}
	}

	if indexDirty {
		_ = w.saveIndexLocked()
	}
	w.mu.Unlock()

	if removed > 0 && w.onEventFn != nil {
		w.onEventFn(LevelInfo, fmt.Sprintf("pruned %d unreferenced world cache asset(s) (freed %.2f MB)",
			removed, float64(freedBytes)/(1024*1024)))
	}
	return removed, freedBytes
}

// ImportReader streams an uploaded world asset (.usdz/.usd/.bundle/.glb) directly to a temporary
// file on disk (zero full-file RAM buffering) and indexes it into VRMCHNK1 convergent storage.
func (w *WorldStore) ImportReader(r io.Reader, fileName string) (WorldAssetMeta, error) {
	baseName := filepath.Base(strings.TrimSpace(fileName))
	if baseName == "" || baseName == "." || baseName == "/" || !isAllowedUSDExtension(baseName) {
		return WorldAssetMeta{}, ErrInvalidUSDZFile
	}
	ext := strings.ToLower(filepath.Ext(baseName))

	tmp, err := os.CreateTemp(w.dir, ".upload-*"+ext)
	if err != nil {
		return WorldAssetMeta{}, fmt.Errorf("create upload temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	written, copyErr := io.Copy(tmp, io.LimitReader(r, w.maxBytes+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		return WorldAssetMeta{}, fmt.Errorf("read uploaded world asset: %w", copyErr)
	}
	if closeErr != nil {
		return WorldAssetMeta{}, closeErr
	}
	if written <= 0 {
		return WorldAssetMeta{}, fmt.Errorf("%w: empty upload", ErrInvalidUSDZFile)
	}
	if written > w.maxBytes {
		return WorldAssetMeta{}, fmt.Errorf("%w: %d > %d", ErrWorldAssetTooLarge, written, w.maxBytes)
	}

	meta, err := w.IndexLocalUSDZ(tmpPath)
	if err != nil {
		return WorldAssetMeta{}, err
	}

	normTmp := normalizeSourceKey(tmpPath)
	w.mu.Lock()
	delete(w.bySource, normTmp)
	if stored, ok := w.assets[meta.BlobHash]; ok {
		stored.FileName = baseName
		if stored.SourcePath == normTmp {
			stored.SourcePath = ""
			stored.SourceSize = 0
			stored.SourceMod = 0
		}
		if stored.AssetKind == WorldAssetKindBundle && stored.BundleScene == "" {
			stored.BundleScene = strings.TrimSpace(strings.TrimSuffix(baseName, filepath.Ext(baseName)))
		}
		w.assets[meta.BlobHash] = stored
		meta = stored
		_ = w.saveIndexLocked()
	}
	w.mu.Unlock()
	return meta, nil
}
