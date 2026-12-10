package core

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// FindSpatialBundleCLI locates PICO SDK's `spatialbundle` compiler executable if present on the machine.
func FindSpatialBundleCLI() string {
	var candidates []string
	if envBin := strings.TrimSpace(os.Getenv("PICO_SPATIALBUNDLE_BIN")); envBin != "" {
		candidates = append(candidates, envBin)
	}
	if picoHome := strings.TrimSpace(os.Getenv("PICO_HOME")); picoHome != "" {
		candidates = append(candidates,
			filepath.Join(picoHome, "6.3", "editor", "spatialbundle.exe"),
			filepath.Join(picoHome, "6.3", "editor", "SpatialEditor", "spatialbundle.exe"),
			filepath.Join(picoHome, "6.3", "editor", "spatialbundle"),
			filepath.Join(picoHome, "6.3", "editor", "SpatialEditor", "spatialbundle"),
		)
		if matches, err := filepath.Glob(filepath.Join(picoHome, "*", "editor", "spatialbundle*")); err == nil {
			candidates = append(candidates, matches...)
		}
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			`E:\AndroidSDK\PICO\6.3\editor\spatialbundle.exe`,
			`C:\AndroidSDK\PICO\6.3\editor\spatialbundle.exe`,
			`E:\AndroidSDK\PICO\6.3\editor\SpatialEditor\spatialbundle.exe`,
			`C:\AndroidSDK\PICO\6.3\editor\SpatialEditor\spatialbundle.exe`,
		)
	}
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return filepath.Clean(cand)
		}
	}
	for _, name := range []string{"spatialbundle", "spatialbundle.exe"} {
		if p, err := exec.LookPath(name); err == nil && strings.TrimSpace(p) != "" {
			return filepath.Clean(p)
		}
	}
	return ""
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func sanitizeASCIIStem(stem string) string {
	var b strings.Builder
	for i := 0; i < len(stem); i++ {
		ch := stem[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' || ch == '.' || ch == ' ' {
			b.WriteByte(ch)
		} else if ch == '/' || ch == '\\' {
			b.WriteByte('_')
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "Scene"
	}
	return out
}

func createASCIIStagingDir() (string, error) {
	dir, err := os.MkdirTemp("", "vrmlan-sb-*")
	if err == nil && isASCIIString(dir) {
		return dir, nil
	}
	if err == nil {
		_ = os.RemoveAll(dir)
	}
	if runtime.GOOS == "windows" {
		for _, base := range []string{`C:\Temp`, `E:\Temp`, `C:\`, `E:\`} {
			if st, statErr := os.Stat(base); statErr == nil && st.IsDir() {
				if alt, altErr := os.MkdirTemp(base, "vrmlan-sb-*"); altErr == nil && isASCIIString(alt) {
					return alt, nil
				}
			}
		}
	}
	return os.MkdirTemp("", "vrmlan-sb-*")
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

// CompileUSDZToBundle invokes PICO's `spatialbundle` CLI in an ASCII staging directory to compile
// usdzPath (e.g. a Spatial Editor ShaderGraph USDZ) into a `.bundle` file, returning
// (outputBundlePath, primarySceneName, error).
func CompileUSDZToBundle(ctx context.Context, usdzPath, outputBundlePath string) (string, string, error) {
	cliPath := FindSpatialBundleCLI()
	if cliPath == "" {
		return "", "", errors.New("未找到 PICO spatialbundle 工具，请确认已安装 PICO SDK 6.3 或设置 PICO_HOME")
	}

	normIn := normalizeSourceKey(usdzPath)
	st, err := os.Stat(normIn)
	if err != nil || st.IsDir() {
		return "", "", fmt.Errorf("%w: %s", ErrInvalidUSDZFile, usdzPath)
	}
	extLower := strings.ToLower(filepath.Ext(normIn))
	var fmtArg string
	switch extLower {
	case ".usdz", ".usda", ".usdc", ".usd":
		fmtArg = strings.TrimPrefix(extLower, ".")
	default:
		return "", "", fmt.Errorf("仅支持将 .usdz / .usd / .usda / .usdc 编译为 .bundle: %s", filepath.Base(normIn))
	}

	outTarget := strings.TrimSpace(outputBundlePath)
	if outTarget == "" {
		stem := strings.TrimSuffix(filepath.Base(normIn), filepath.Ext(normIn))
		outTarget = filepath.Join(filepath.Dir(normIn), stem+".bundle")
	}
	outTarget = normalizeSourceKey(outTarget)

	stageDir, err := createASCIIStagingDir()
	if err != nil {
		return "", "", fmt.Errorf("创建临时编译目录失败: %w", err)
	}
	defer os.RemoveAll(stageDir)

	inDir := filepath.Join(stageDir, "in")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		return "", "", err
	}

	origStem := strings.TrimSuffix(filepath.Base(normIn), filepath.Ext(normIn))
	asciiStem := sanitizeASCIIStem(origStem)
	stagedInput := filepath.Join(inDir, asciiStem+extLower)
	if err := copyFile(normIn, stagedInput); err != nil {
		return "", "", fmt.Errorf("拷贝模型至临时目录失败: %w", err)
	}

	tmpOutBundle := filepath.Join(stageDir, asciiStem+".bundle")
	cmd := exec.CommandContext(
		ctx,
		cliPath,
		"pack",
		"-s", inDir,
		"-o", tmpOutBundle,
		"--formats", fmtArg,
		"--compress-textures",
		"--override-output",
	)
	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		msg := strings.TrimSpace(string(output))
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		if msg != "" {
			return "", "", fmt.Errorf("spatialbundle 编译失败 (%v): %s", runErr, msg)
		}
		return "", "", fmt.Errorf("spatialbundle 编译失败: %w", runErr)
	}

	if !IsSpatialBundleFile(tmpOutBundle) {
		return "", "", errors.New("spatialbundle 未生成有效的 .bundle 文件")
	}
	scenes, _ := InspectBundleScenes(tmpOutBundle)
	primaryScene := asciiStem
	if len(scenes) > 0 && strings.TrimSpace(scenes[0]) != "" {
		primaryScene = strings.TrimSpace(scenes[0])
	}

	if err := os.MkdirAll(filepath.Dir(outTarget), 0o755); err != nil {
		return "", "", err
	}
	outTmp := outTarget + ".tmp"
	_ = os.Remove(outTmp)
	if err := copyFile(tmpOutBundle, outTmp); err != nil {
		return "", "", fmt.Errorf("写入输出 .bundle 失败: %w", err)
	}
	if err := os.Rename(outTmp, outTarget); err != nil {
		_ = os.Remove(outTarget)
		if err2 := os.Rename(outTmp, outTarget); err2 != nil {
			_ = os.Remove(outTmp)
			return "", "", err2
		}
	}
	return outTarget, primaryScene, nil
}
