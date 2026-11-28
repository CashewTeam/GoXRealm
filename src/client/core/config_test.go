package core

import (
	"path/filepath"
	"testing"
)

func TestNormalizeCameraMode(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "third"},
		{"third", "third"},
		{"THIRD", "third"},
		{"invalid", "third"},
		{"first", "first"},
		{" FIRST ", "first"},
	}
	for _, tc := range cases {
		if got := NormalizeCameraMode(tc.in); got != tc.want {
			t.Fatalf("NormalizeCameraMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestClientProfileStoreCameraModePersistence(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "client_config.json")

	store, err := LoadOrCreateProfileStore(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreateProfileStore failed: %v", err)
	}
	if store.CameraMode != "third" {
		t.Fatalf("default CameraMode = %q, want %q", store.CameraMode, "third")
	}

	store.CameraMode = "first"
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore failed: %v", err)
	}

	reloaded, err := LoadOrCreateProfileStore(cfgPath)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if reloaded.CameraMode != "first" {
		t.Fatalf("reloaded CameraMode = %q, want %q", reloaded.CameraMode, "first")
	}
}
