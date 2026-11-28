package core

import (
	"path/filepath"
	"testing"
)

func TestBotConfigDefaultsAndNormalize(t *testing.T) {
	def := DefaultBotConfig()
	if def.ListenAddr != "127.0.0.1:25600" {
		t.Fatalf("ListenAddr = %q, want 127.0.0.1:25600", def.ListenAddr)
	}
	if len(def.AuthToken) != 32 {
		t.Fatalf("len(AuthToken) = %d, want 32", len(def.AuthToken))
	}
	if def.VmcUdpAddr != "127.0.0.1:39539" {
		t.Fatalf("VmcUdpAddr = %q, want 127.0.0.1:39539", def.VmcUdpAddr)
	}
	if def.VmcBlendMode != VmcBlendModeUpperBody {
		t.Fatalf("VmcBlendMode = %q, want %q", def.VmcBlendMode, VmcBlendModeUpperBody)
	}
	if !def.MuteOutputAudio || !def.LowPowerRender {
		t.Fatalf("expected MuteOutputAudio & LowPowerRender true by default, got %+v", def)
	}

	custom := BotConfig{
		ListenAddr:   "",
		AuthToken:    "",
		VmcBlendMode: "INVALID",
	}
	custom.Normalize()
	if custom.ListenAddr != "127.0.0.1:25600" || len(custom.AuthToken) != 32 || custom.VmcBlendMode != VmcBlendModeUpperBody {
		t.Fatalf("unexpected normalized BotConfig: %+v", custom)
	}

	custom.VmcBlendMode = " FULL "
	custom.Normalize()
	if custom.VmcBlendMode != VmcBlendModeFull {
		t.Fatalf("VmcBlendMode = %q, want %q", custom.VmcBlendMode, VmcBlendModeFull)
	}
}

func TestBotConfigPersistence(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "bot_config.json")

	created, err := LoadOrCreateBotConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreateBotConfig create failed: %v", err)
	}
	if len(created.AuthToken) != 32 {
		t.Fatalf("expected 32-char token, got %q", created.AuthToken)
	}

	created.ListenAddr = "127.0.0.1:25601"
	created.VmcUdpEnabled = true
	created.VmcBlendMode = VmcBlendModeFull
	created.MuteOutputAudio = false
	created.LowPowerRender = false
	if err := SaveBotConfig(cfgPath, created); err != nil {
		t.Fatalf("SaveBotConfig failed: %v", err)
	}

	reloaded, err := LoadOrCreateBotConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreateBotConfig reload failed: %v", err)
	}
	if reloaded != created {
		t.Fatalf("reloaded = %+v, want %+v", reloaded, created)
	}
}
