package core

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	WorldAssetKindUSDZ   = "usdz"
	WorldAssetKindBundle = "bundle"
	WorldAssetKindGLB    = "glb"
)

// IsGLBFile reports whether path has a .glb or .gltf suffix.
func IsGLBFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	return ext == ".glb" || ext == ".gltf"
}

// IsSpatialBundleFile reports whether path appears to be a PICO Spatial Editor AssetBundle
// (either by `.bundle` suffix or by inspecting the ZIP central directory for `BundleInfo.json` /
// `AssetInfo.json` / `*.scene.data` without decompressing Zstd entries).
func IsSpatialBundleFile(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	if strings.EqualFold(filepath.Ext(trimmed), ".bundle") {
		return true
	}
	zr, err := zip.OpenReader(trimmed)
	if err != nil {
		return false
	}
	defer zr.Close()
	for _, f := range zr.File {
		name := strings.ReplaceAll(strings.TrimSpace(f.Name), "\\", "/")
		if name == "BundleInfo.json" || name == "AssetInfo.json" || strings.HasSuffix(name, ".scene.data") {
			return true
		}
	}
	return false
}

// DetectUSDZShaderGraph checks whether a `.usdz` / `.usd` file contains Spatial Editor
// `materialType = "SHADER_GRAPH"` overrides, returning (hasShaderGraph, materialCount).
func DetectUSDZShaderGraph(usdzPath string) (bool, int) {
	zr, err := zip.OpenReader(strings.TrimSpace(usdzPath))
	if err != nil {
		return false, 0
	}
	defer zr.Close()

	const maxUsdaScanBytes = 16 * 1024 * 1024
	total := 0
	needle := []byte(`"SHADER_GRAPH"`)
	for _, f := range zr.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".usda") {
			continue
		}
		if f.UncompressedSize64 > maxUsdaScanBytes {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxUsdaScanBytes))
		_ = rc.Close()
		if err != nil {
			continue
		}
		total += bytes.Count(data, needle)
	}
	return total > 0, total
}

// InspectBundleScenes extracts scene model names (for `AssetBundle.loadModelSuspend(name)`)
// from a `.bundle` file's `AssetInfo.json` protobuf index.
// If `tar` is unavailable on the host, it validates the ZIP central directory and returns (nil, nil)
// so callers can gracefully fall back to the `.bundle` filename stem.
func InspectBundleScenes(bundlePath string) ([]string, error) {
	trimmed := strings.TrimSpace(bundlePath)
	zr, err := zip.OpenReader(trimmed)
	if err != nil {
		return nil, err
	}
	hasSceneOrManifest := false
	hasAssetInfo := false
	for _, f := range zr.File {
		name := strings.ReplaceAll(strings.TrimSpace(f.Name), "\\", "/")
		if name == "AssetInfo.json" {
			hasAssetInfo = true
			hasSceneOrManifest = true
		} else if name == "BundleInfo.json" || strings.HasSuffix(name, ".scene.data") {
			hasSceneOrManifest = true
		}
	}
	_ = zr.Close()

	if !hasSceneOrManifest {
		return nil, errors.New("not a PICO AssetBundle archive")
	}
	if !hasAssetInfo {
		return nil, nil
	}

	raw, err := exec.Command("tar", "-xOf", trimmed, "AssetInfo.json").Output()
	if err != nil || len(raw) == 0 {
		return nil, nil
	}
	return parseAssetInfoScenes(raw), nil
}

// parseAssetInfoScenes extracts ordered unique scene names from the `spatial::asset::AssetInfo`
// protobuf entries inside `AssetInfo.json`.
// Each scene record carries: field 1="scene" (`\x0a\x05scene`), field 2=id (`\x10 <varint>`),
// field 3=name (`\x1a <varint len> <utf8>`), field 4=path (`\x22 <varint len> <utf8>`).
func parseAssetInfoScenes(raw []byte) []string {
	sig := []byte{0x0a, 0x05, 's', 'c', 'e', 'n', 'e', 0x10}
	seen := make(map[string]struct{})
	var scenes []string

	pos := 0
	for pos < len(raw) {
		rel := bytes.Index(raw[pos:], sig)
		if rel < 0 {
			break
		}
		cursor := pos + rel + len(sig)
		pos = pos + rel + len(sig)

		// field 2: varint asset id
		_, n := binary.Uvarint(raw[cursor:])
		if n <= 0 {
			continue
		}
		cursor += n

		// field 3: length-delimited UTF-8 name
		if cursor >= len(raw) || raw[cursor] != 0x1a {
			continue
		}
		cursor++
		nameLen, n := binary.Uvarint(raw[cursor:])
		if n <= 0 || nameLen == 0 || nameLen > 512 || cursor+n+int(nameLen) > len(raw) {
			continue
		}
		cursor += n
		nameBytes := raw[cursor : cursor+int(nameLen)]
		cursor += int(nameLen)
		if !utf8.Valid(nameBytes) {
			continue
		}
		sceneName := strings.TrimSpace(string(nameBytes))

		// optional field 4: length-delimited UTF-8 scene path (e.g. "/Classroom")
		if cursor < len(raw) && raw[cursor] == 0x22 {
			cursor++
			pathLen, n2 := binary.Uvarint(raw[cursor:])
			if n2 > 0 && pathLen > 0 && pathLen <= 512 && cursor+n2+int(pathLen) <= len(raw) {
				cursor += n2
				pathBytes := raw[cursor : cursor+int(pathLen)]
				if utf8.Valid(pathBytes) {
					trimmedPath := strings.TrimPrefix(strings.TrimSpace(string(pathBytes)), "/")
					if trimmedPath != "" {
						sceneName = trimmedPath
					}
				}
			}
		}

		if sceneName == "" {
			continue
		}
		if _, dup := seen[sceneName]; dup {
			continue
		}
		seen[sceneName] = struct{}{}
		scenes = append(scenes, sceneName)
	}
	return scenes
}
