package apppath

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const AppName = "VRMLanServer"

// IsMacOSAppBundle reports whether the current process appears to be running
// inside a macOS .app bundle or launched with "/" as its working directory.
func IsMacOSAppBundle() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	if exe, err := os.Executable(); err == nil && isMacOSBundleExec(exe) {
		return true
	}
	if wd, err := os.Getwd(); err != nil || wd == "/" {
		return true
	}
	return false
}

func isMacOSBundleExec(exePath string) bool {
	if strings.TrimSpace(exePath) == "" {
		return false
	}
	slashed := strings.ReplaceAll(filepath.Clean(exePath), "\\", "/")
	return strings.Contains(slashed, ".app/Contents/MacOS/")
}

// BundleResourcesDir returns the <Bundle>.app/Contents/Resources directory
// when running inside a macOS .app bundle, or "" otherwise.
func BundleResourcesDir() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return bundleResourcesDirFromExec(exe)
}

func bundleResourcesDirFromExec(exePath string) string {
	if !isMacOSBundleExec(exePath) {
		return ""
	}
	slashed := strings.ReplaceAll(filepath.Clean(exePath), "\\", "/")
	idx := strings.Index(slashed, ".app/Contents/MacOS/")
	if idx < 0 {
		return ""
	}
	contentsRoot := slashed[:idx+len(".app/Contents")]
	return filepath.Join(filepath.FromSlash(contentsRoot), "Resources")
}

// ConfigPath returns explicitPath if non-empty; otherwise inside a macOS .app
// bundle it resolves under ~/Library/Application Support/VRMLanServer/, and
// in normal CLI runs it returns defaultFileName in the working directory.
func ConfigPath(explicitPath, defaultFileName string) string {
	if trimmed := strings.TrimSpace(explicitPath); trimmed != "" {
		return trimmed
	}
	if IsMacOSAppBundle() {
		if dir, err := os.UserConfigDir(); err == nil && dir != "" {
			return filepath.Join(dir, AppName, defaultFileName)
		}
	}
	return defaultFileName
}

// CacheDir returns the cache directory for subdir. Inside a macOS .app bundle
// it resolves under ~/Library/Caches/VRMLanServer/<subdir>; otherwise ./cache/<subdir>.
func CacheDir(subdir string) string {
	if IsMacOSAppBundle() {
		if dir, err := os.UserCacheDir(); err == nil && dir != "" {
			return filepath.Join(dir, AppName, subdir)
		}
	}
	return filepath.Join(".", "cache", subdir)
}

// ResolveServerCacheDir resolves a server avatar cache directory path so relative
// defaults like "./cache/avatars" do not attempt writes under "/" in a macOS .app bundle.
func ResolveServerCacheDir(configured string) string {
	trimmed := strings.TrimSpace(configured)
	if trimmed == "" {
		return CacheDir("avatars")
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	if IsMacOSAppBundle() {
		return CacheDir(resolveRelativeCacheSubdir(trimmed))
	}
	return trimmed
}

func resolveRelativeCacheSubdir(configured string) string {
	slashed := strings.ReplaceAll(strings.TrimSpace(configured), "\\", "/")
	for strings.HasPrefix(slashed, "./") {
		slashed = strings.TrimPrefix(slashed, "./")
	}
	slashed = strings.TrimPrefix(slashed, "/")
	slashed = strings.TrimPrefix(slashed, "cache/")
	slashed = strings.Trim(slashed, "/")
	if slashed == "" || slashed == "." || slashed == "cache" {
		return "avatars"
	}
	return filepath.FromSlash(slashed)
}

// ResolveAssetPath locates a read-only asset path (such as ASR binary or model dir)
// across working directory, macOS .app/Contents/Resources, executable directory,
// and user Application Support directory.
func ResolveAssetPath(relOrAbs string) (string, error) {
	trimmed := strings.TrimSpace(relOrAbs)
	if trimmed == "" {
		return "", os.ErrNotExist
	}
	normalized := trimmed
	if runtime.GOOS != "windows" {
		normalized = strings.ReplaceAll(normalized, "\\", "/")
	}
	cleaned := filepath.Clean(normalized)
	if filepath.IsAbs(cleaned) {
		return cleaned, nil
	}

	var roots []string
	if wd, err := os.Getwd(); err == nil && wd != "" {
		if runtime.GOOS != "darwin" || wd != "/" {
			roots = append(roots, wd)
		}
	}
	if resDir := BundleResourcesDir(); resDir != "" {
		roots = append(roots, resDir)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		roots = append(roots, filepath.Dir(exe))
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		roots = append(roots, filepath.Join(cfgDir, AppName))
	}

	if resolved, ok := resolveAssetPathInRoots(cleaned, roots); ok {
		return resolved, nil
	}
	return filepath.Abs(cleaned)
}

func resolveAssetPathInRoots(rel string, roots []string) (string, bool) {
	seen := make(map[string]struct{}, len(roots))
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		cleanRoot := filepath.Clean(root)
		if _, dup := seen[cleanRoot]; dup {
			continue
		}
		seen[cleanRoot] = struct{}{}
		candidate := filepath.Join(cleanRoot, rel)
		if _, err := os.Stat(candidate); err == nil {
			return candidate, true
		}
	}
	return "", false
}
