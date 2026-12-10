package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CompanionGLBPath returns the default companion .glb path alongside usdzPath
// (e.g. Classroom.usdz -> Classroom.glb). Returns empty string for empty paths
// or paths that are already .glb/.gltf.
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

func resolveConverterScriptPath() (string, error) {
	candidates := make([]string, 0, 6)
	if wd, err := os.Getwd(); err == nil {
		dir := wd
		for i := 0; i < 6; i++ {
			candidates = append(candidates, filepath.Join(dir, "scripts", "usdz_to_glb.py"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for i := 0; i < 5; i++ {
			candidates = append(candidates, filepath.Join(dir, "scripts", "usdz_to_glb.py"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", errors.New("scripts/usdz_to_glb.py not found")
}

func findPythonCommand() (string, []string, error) {
	if py, err := exec.LookPath("python"); err == nil {
		return py, nil, nil
	}
	if py3, err := exec.LookPath("python3"); err == nil {
		return py3, nil, nil
	}
	if pyLauncher, err := exec.LookPath("py"); err == nil {
		return pyLauncher, []string{"-3"}, nil
	}
	return "", nil, errors.New("python interpreter not found in PATH")
}

// EnsureGLBFromUSDZ runs scripts/usdz_to_glb.py to convert usdzPath into glbOutPath.
// If glbOutPath is empty, the sibling CompanionGLBPath(usdzPath) is used.
func EnsureGLBFromUSDZ(ctx context.Context, usdzPath string, glbOutPath string) (string, error) {
	src := filepath.Clean(strings.TrimSpace(usdzPath))
	if src == "" {
		return "", errors.New("usdz path is empty")
	}
	st, err := os.Stat(src)
	if err != nil || st.IsDir() {
		return "", fmt.Errorf("source usd file not found: %s", src)
	}
	out := strings.TrimSpace(glbOutPath)
	if out == "" {
		out = CompanionGLBPath(src)
	}
	out = filepath.Clean(out)
	if out == "" {
		return "", errors.New("failed to determine output .glb path")
	}

	scriptPath, err := resolveConverterScriptPath()
	if err != nil {
		return "", err
	}
	pyBin, pyPrefix, err := findPythonCommand()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", err
	}

	args := append([]string{}, pyPrefix...)
	args = append(args, scriptPath, src, out)
	cmd := exec.CommandContext(ctx, pyBin, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = strings.TrimSpace(outBuf.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("usdz_to_glb conversion failed: %s", msg)
	}
	gst, err := os.Stat(out)
	if err != nil || gst.IsDir() || gst.Size() <= 0 {
		return "", fmt.Errorf("converted glb file is missing or empty: %s", out)
	}
	return out, nil
}
