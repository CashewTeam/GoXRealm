package apppath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMacOSBundleDetectionFromExec(t *testing.T) {
	bundleExec := "/Applications/VRMLanClient.app/Contents/MacOS/vrm-client-desktop"
	if !isMacOSBundleExec(bundleExec) {
		t.Fatalf("expected %q to be detected as macOS .app bundle executable", bundleExec)
	}
	wantRes := filepath.FromSlash("/Applications/VRMLanClient.app/Contents/Resources")
	if got := bundleResourcesDirFromExec(bundleExec); got != wantRes {
		t.Fatalf("bundleResourcesDirFromExec(%q) = %q, want %q", bundleExec, got, wantRes)
	}

	cliExec := "/usr/local/bin/vrm-client-desktop"
	if isMacOSBundleExec(cliExec) {
		t.Fatalf("expected %q NOT to be detected as macOS .app bundle executable", cliExec)
	}
	if got := bundleResourcesDirFromExec(cliExec); got != "" {
		t.Fatalf("bundleResourcesDirFromExec(%q) = %q, want empty", cliExec, got)
	}
}

func TestResolveRelativeCacheSubdir(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"./cache/avatars", "avatars"},
		{"cache/client_avatars", "client_avatars"},
		{`.\cache\avatars`, "avatars"},
		{"custom_cache", "custom_cache"},
		{"", "avatars"},
		{"./cache", "avatars"},
	}
	for _, tc := range cases {
		if got := resolveRelativeCacheSubdir(tc.in); got != tc.want {
			t.Errorf("resolveRelativeCacheSubdir(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveAssetPathInRootsOrder(t *testing.T) {
	root1 := t.TempDir()
	root2 := t.TempDir()
	root3 := t.TempDir()

	rel := filepath.Join("assets", "asr", "sherpa-onnx-online-websocket-server")
	target2 := filepath.Join(root2, rel)
	if err := os.MkdirAll(filepath.Dir(target2), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target2, []byte("bin2"), 0o755); err != nil {
		t.Fatal(err)
	}

	target3 := filepath.Join(root3, rel)
	if err := os.MkdirAll(filepath.Dir(target3), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target3, []byte("bin3"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, ok := resolveAssetPathInRoots(rel, []string{root1, root2, root3})
	if !ok || got != target2 {
		t.Fatalf("resolveAssetPathInRoots = (%q, %v), want (%q, true)", got, ok, target2)
	}

	if _, ok := resolveAssetPathInRoots(filepath.Join("assets", "missing"), []string{root1, root2}); ok {
		t.Fatalf("expected missing asset not to resolve")
	}
}
