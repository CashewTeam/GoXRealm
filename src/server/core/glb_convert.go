package core

import (
	"os"
	"path/filepath"
	"strings"
)

// CompanionGLBPath returns the default companion .glb path alongside usdzPath
// (e.g. Classroom.usdz -> Classroom.glb, Classroom.bundle -> Classroom.glb).
// If usdzPath is already a .glb/.gltf file, it returns the cleaned path itself.
func CompanionGLBPath(usdzPath string) string {
	trimmed := strings.TrimSpace(usdzPath)
	if trimmed == "" {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(trimmed))
	if ext == ".glb" || ext == ".gltf" {
		return filepath.Clean(trimmed)
	}
	base := strings.TrimSuffix(trimmed, filepath.Ext(trimmed))
	if base == "" {
		return ""
	}
	return filepath.Clean(base + ".glb")
}

// FindExistingCompanionGLB returns the sibling <stem>.glb path if it exists as
// a non-empty regular file alongside usdzPath; otherwise returns empty string.
func FindExistingCompanionGLB(usdzPath string) string {
	cand := CompanionGLBPath(usdzPath)
	if cand == "" {
		return ""
	}
	info, err := os.Stat(cand)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return ""
	}
	return cand
}

// FindExistingCompanionUSDZ returns a sibling <stem>.usdz / .bundle / .usd path
// alongside glbPath if one exists as a non-empty regular file; otherwise returns empty string.
func FindExistingCompanionUSDZ(glbPath string) string {
	trimmed := strings.TrimSpace(glbPath)
	if trimmed == "" {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(trimmed))
	if ext != ".glb" && ext != ".gltf" {
		return ""
	}
	base := strings.TrimSuffix(trimmed, filepath.Ext(trimmed))
	if base == "" {
		return ""
	}
	for _, candExt := range []string{".usdz", ".bundle", ".usd", ".usdc", ".usda"} {
		cand := filepath.Clean(base + candExt)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Size() > 0 {
			return cand
		}
	}
	return ""
}
