package builtinworlds

import (
	"archive/zip"
	"bufio"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/protocol"
)

//go:embed assets/spring_classroom/* assets/private_cinema/*
var embeddedAssets embed.FS

const ioBufferBytes = 64 * 1024

// ImageSlice describes a single JPEG/PNG texture slice copied from the USDZ archive
// to reassemble the companion GLB byte-for-byte without duplicating textures.
type ImageSlice struct {
	USDZEntry  string `json:"usdzEntry"`
	ByteLength int    `json:"byteLength"`
	PadBytes   int    `json:"padBytes"`
}

// Manifest mirrors the shared `<Name>.glb.manifest.json` format used by PICO, Godot, and Server.
type Manifest struct {
	Version           int          `json:"version"`
	ID                string       `json:"id"`
	WorldID           string       `json:"worldId,omitempty"`
	DisplayName       string       `json:"displayName"`
	Description       string       `json:"description,omitempty"`
	DefaultLayoutType int          `json:"defaultLayoutType,omitempty"`
	USDZFileName      string       `json:"usdzFileName"`
	GLBFileName       string       `json:"glbFileName"`
	ShellFileName     string       `json:"shellFileName"`
	CoverFileName     string       `json:"coverFileName"`
	USDZSize          int64        `json:"usdzSize"`
	USDZPlainSHA256   string       `json:"usdzPlainSha256"`
	USDZBlobSHA256    string       `json:"usdzBlobSha256"`
	GLBSize           int64        `json:"glbSize"`
	GLBPlainSHA256    string       `json:"glbPlainSha256"`
	GLBBlobSHA256     string       `json:"glbBlobSha256"`
	ShellSize         int64        `json:"shellSize"`
	Images            []ImageSlice `json:"images"`
}

// Spec describes one embedded built-in 3D world shipped inside the standalone server binary.
type Spec struct {
	ID                string
	WorldID           string
	AssetDir          string
	ManifestFileName  string
	DefaultName       string
	DefaultDesc       string
	DefaultLayoutType protocol.RoomLayoutType
}

// PreparedWorld contains extracted & verified disk paths for one built-in world.
type PreparedWorld struct {
	ID                string
	WorldID           string
	DisplayName       string
	Description       string
	DefaultLayoutType protocol.RoomLayoutType
	USDZPath          string
	GLBPath           string
	CoverPath         string
	Manifest          Manifest
}

// Specs defines the canonical ordered list of built-in 3D worlds bundled into standalone servers.
var Specs = []Spec{
	{
		ID:                "spring_classroom",
		WorldID:           protocol.BuiltInDemoWorldID,
		AssetDir:          "assets/spring_classroom",
		ManifestFileName:  "SpringClassroom.glb.manifest.json",
		DefaultName:       "春季教室 (演示)",
		DefaultDesc:       "内置演示世界（支持 PICO 与 Godot 端体验）",
		DefaultLayoutType: protocol.RoomLayoutRound,
	},
	{
		ID:                "private_cinema",
		WorldID:           protocol.BuiltInCinemaWorldID,
		AssetDir:          "assets/private_cinema",
		ManifestFileName:  "PrivateCinema.glb.manifest.json",
		DefaultName:       "私人影院",
		DefaultDesc:       "内置私人观影影院世界（支持 7 人并排巨幕观影，兼容 PICO 与 Godot 端）",
		DefaultLayoutType: protocol.RoomLayoutSideBySide,
	},
}

var extractMu sync.Mutex

// DefaultExtractRoot returns a sibling builtin_worlds directory outside worldCacheDir.
func DefaultExtractRoot(worldCacheDir string) string {
	cleaned := strings.TrimSpace(worldCacheDir)
	if cleaned == "" {
		return filepath.Join(".", "cache", "builtin_worlds")
	}
	return filepath.Join(filepath.Dir(filepath.Clean(cleaned)), "builtin_worlds")
}

// LoadManifest reads and parses the embedded manifest JSON for spec.
func LoadManifest(spec Spec) (Manifest, error) {
	raw, err := embeddedAssets.ReadFile(path.Join(spec.AssetDir, spec.ManifestFileName))
	if err != nil {
		return Manifest{}, fmt.Errorf("read embedded manifest %s: %w", spec.ID, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse embedded manifest %s: %w", spec.ID, err)
	}
	m.USDZPlainSHA256 = strings.ToLower(strings.TrimSpace(m.USDZPlainSHA256))
	m.USDZBlobSHA256 = strings.ToLower(strings.TrimSpace(m.USDZBlobSHA256))
	m.GLBPlainSHA256 = strings.ToLower(strings.TrimSpace(m.GLBPlainSHA256))
	m.GLBBlobSHA256 = strings.ToLower(strings.TrimSpace(m.GLBBlobSHA256))
	if strings.TrimSpace(m.ID) == "" {
		m.ID = spec.ID
	}
	if strings.TrimSpace(m.WorldID) == "" {
		m.WorldID = spec.WorldID
	}
	if strings.TrimSpace(m.DisplayName) == "" {
		m.DisplayName = spec.DefaultName
	}
	if strings.TrimSpace(m.Description) == "" {
		m.Description = spec.DefaultDesc
	}
	return m, nil
}

// PrepareOne extracts the USDZ + cover and streaming-reassembles the companion GLB for spec under baseDir/<id>.
func PrepareOne(spec Spec, baseDir string) (PreparedWorld, error) {
	extractMu.Lock()
	defer extractMu.Unlock()

	m, err := LoadManifest(spec)
	if err != nil {
		return PreparedWorld{}, err
	}
	targetDir := filepath.Join(baseDir, spec.ID)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return PreparedWorld{}, fmt.Errorf("mkdir %s: %w", targetDir, err)
	}

	usdzPath := filepath.Join(targetDir, m.USDZFileName)
	usdzMarker := fmt.Sprintf("%s:%d", m.USDZPlainSHA256, m.USDZSize)
	if err := ensureEmbeddedFile(path.Join(spec.AssetDir, m.USDZFileName), usdzPath, m.USDZSize, m.USDZPlainSHA256, usdzMarker); err != nil {
		return PreparedWorld{}, fmt.Errorf("extract usdz %s: %w", spec.ID, err)
	}

	coverPath := ""
	if strings.TrimSpace(m.CoverFileName) != "" {
		coverPath = filepath.Join(targetDir, m.CoverFileName)
		coverAsset := path.Join(spec.AssetDir, m.CoverFileName)
		if info, statErr := embeddedAssets.ReadFile(coverAsset); statErr == nil {
			coverMarker := fmt.Sprintf("%s:%d", m.USDZPlainSHA256, len(info))
			if err := ensureEmbeddedFile(coverAsset, coverPath, int64(len(info)), "", coverMarker); err != nil {
				return PreparedWorld{}, fmt.Errorf("extract cover %s: %w", spec.ID, err)
			}
		} else {
			coverPath = ""
		}
	}

	glbPath := filepath.Join(targetDir, m.GLBFileName)
	if err := reassembleGLB(usdzPath, path.Join(spec.AssetDir, m.ShellFileName), m, glbPath); err != nil {
		return PreparedWorld{}, fmt.Errorf("reassemble glb %s: %w", spec.ID, err)
	}

	layout := spec.DefaultLayoutType
	if m.DefaultLayoutType != 0 {
		layout = protocol.NormalizeRoomLayout(protocol.RoomLayoutType(m.DefaultLayoutType))
	}

	return PreparedWorld{
		ID:                m.ID,
		WorldID:           m.WorldID,
		DisplayName:       m.DisplayName,
		Description:       m.Description,
		DefaultLayoutType: layout,
		USDZPath:          usdzPath,
		GLBPath:           glbPath,
		CoverPath:         coverPath,
		Manifest:          m,
	}, nil
}

// PrepareAll extracts and verifies all built-in worlds under baseDir.
func PrepareAll(baseDir string) ([]PreparedWorld, error) {
	out := make([]PreparedWorld, 0, len(Specs))
	for _, spec := range Specs {
		prep, err := PrepareOne(spec, baseDir)
		if err != nil {
			return nil, err
		}
		out = append(out, prep)
	}
	return out, nil
}

// RegisterAll extracts all embedded built-in worlds under baseDir and idempotently registers them on coreSrv.
func RegisterAll(coreSrv *core.Server, baseDir string, fallbackMaxPlayers int) ([]PreparedWorld, error) {
	if coreSrv == nil {
		return nil, errors.New("server is nil")
	}
	prepared, err := PrepareAll(baseDir)
	if err != nil {
		return nil, err
	}
	var errs []string
	for _, w := range prepared {
		if regErr := coreSrv.EnsureBuiltInDemoWorld(core.BuiltInDemoWorldSpec{
			WorldID:           w.WorldID,
			Name:              w.DisplayName,
			Description:       w.Description,
			USDZPath:          w.USDZPath,
			GLBPath:           w.GLBPath,
			CoverPath:         w.CoverPath,
			DefaultMaxPlayers: fallbackMaxPlayers,
			DefaultLayoutType: w.DefaultLayoutType,
		}); regErr != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", w.WorldID, regErr))
		}
	}
	if len(errs) > 0 {
		return prepared, errors.New(strings.Join(errs, "; "))
	}
	return prepared, nil
}

func ensureEmbeddedFile(assetPath, dstPath string, expectedSize int64, expectedSHA256, expectedMarker string) error {
	markerPath := dstPath + ".ok"
	if st, err := os.Stat(dstPath); err == nil && !st.IsDir() && (expectedSize <= 0 || st.Size() == expectedSize) {
		if raw, mErr := os.ReadFile(markerPath); mErr == nil && strings.TrimSpace(string(raw)) == expectedMarker {
			return nil
		}
	}

	in, err := embeddedAssets.Open(assetPath)
	if err != nil {
		return err
	}
	defer in.Close()

	tmpFile, err := os.CreateTemp(filepath.Dir(dstPath), filepath.Base(dstPath)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriterSize(tmpFile, ioBufferBytes)
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(bw, hasher), in)
	flushErr := bw.Flush()
	closeErr := tmpFile.Close()
	if copyErr != nil {
		return copyErr
	}
	if flushErr != nil {
		return flushErr
	}
	if closeErr != nil {
		return closeErr
	}

	if expectedSize > 0 && written != expectedSize {
		return fmt.Errorf("size mismatch for %s: got=%d want=%d", dstPath, written, expectedSize)
	}
	if expectedSHA256 != "" {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if actual != expectedSHA256 {
			return fmt.Errorf("sha256 mismatch for %s: got=%s want=%s", dstPath, actual, expectedSHA256)
		}
	}
	if err := atomicReplace(tmpPath, dstPath); err != nil {
		return err
	}
	cleanupTmp = false
	_ = writeMarkerAtomic(markerPath, expectedMarker)
	return nil
}

func reassembleGLB(usdzPath, shellAssetPath string, m Manifest, outGLBPath string) error {
	markerPath := outGLBPath + ".ok"
	expectedMarker := fmt.Sprintf("%s:%d", m.GLBPlainSHA256, m.GLBSize)
	if st, err := os.Stat(outGLBPath); err == nil && !st.IsDir() && (m.GLBSize <= 0 || st.Size() == m.GLBSize) {
		if raw, mErr := os.ReadFile(markerPath); mErr == nil && strings.TrimSpace(string(raw)) == expectedMarker {
			return nil
		}
	}

	shellFile, err := embeddedAssets.Open(shellAssetPath)
	if err != nil {
		return err
	}
	defer shellFile.Close()

	zr, err := zip.OpenReader(usdzPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	entryIndex := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		entryIndex[f.Name] = f
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(outGLBPath), filepath.Base(outGLBPath)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriterSize(tmpFile, ioBufferBytes)
	hasher := sha256.New()
	mw := io.MultiWriter(bw, hasher)

	var totalWritten int64
	n, err := io.Copy(mw, shellFile)
	if err != nil {
		_ = tmpFile.Close()
		return err
	}
	totalWritten += n

	zeros := make([]byte, 4)
	for _, slice := range m.Images {
		zf, ok := entryIndex[slice.USDZEntry]
		if !ok {
			_ = tmpFile.Close()
			return fmt.Errorf("missing USDZ entry %q during GLB reassembly", slice.USDZEntry)
		}
		rc, openErr := zf.Open()
		if openErr != nil {
			_ = tmpFile.Close()
			return openErr
		}
		copied, copyErr := io.Copy(mw, rc)
		closeErr := rc.Close()
		if copyErr != nil {
			_ = tmpFile.Close()
			return copyErr
		}
		if closeErr != nil {
			_ = tmpFile.Close()
			return closeErr
		}
		if copied != int64(slice.ByteLength) {
			_ = tmpFile.Close()
			return fmt.Errorf("texture length mismatch for %s: got=%d want=%d", slice.USDZEntry, copied, slice.ByteLength)
		}
		totalWritten += copied
		if slice.PadBytes > 0 {
			pad := slice.PadBytes
			if pad > len(zeros) {
				pad = len(zeros)
			}
			pn, pErr := mw.Write(zeros[:pad])
			if pErr != nil {
				_ = tmpFile.Close()
				return pErr
			}
			totalWritten += int64(pn)
		}
	}

	flushErr := bw.Flush()
	closeErr := tmpFile.Close()
	if flushErr != nil {
		return flushErr
	}
	if closeErr != nil {
		return closeErr
	}

	if m.GLBSize > 0 && totalWritten != m.GLBSize {
		return fmt.Errorf("reassembled GLB size mismatch: got=%d want=%d", totalWritten, m.GLBSize)
	}
	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if m.GLBPlainSHA256 != "" && actualSHA != m.GLBPlainSHA256 {
		return fmt.Errorf("reassembled GLB sha256 mismatch: got=%s want=%s", actualSHA, m.GLBPlainSHA256)
	}

	if err := atomicReplace(tmpPath, outGLBPath); err != nil {
		return err
	}
	cleanupTmp = false
	_ = writeMarkerAtomic(markerPath, expectedMarker)
	return nil
}

func atomicReplace(src, dst string) error {
	_ = os.Remove(dst)
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	_ = os.Remove(src)
	return nil
}

func writeMarkerAtomic(markerPath, content string) error {
	tmp := markerPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	if err := atomicReplace(tmp, markerPath); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(markerPath, []byte(content), 0o644)
	}
	return nil
}
