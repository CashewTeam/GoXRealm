package core

import (
	"path/filepath"
	"runtime"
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
	if def.AsrEnabled || def.AsrNumThreads != 2 || def.AsrVadSilenceMs != 1000 ||
		def.AsrVadThreshold != 0.020 || def.AsrMinSpeechMs != 200 ||
		def.AsrBinPath != DefaultAsrBinPath() || def.AsrModelDir != defaultAsrModelDir {
		t.Fatalf("unexpected ASR defaults: %+v", def)
	}

	custom := BotConfig{
		ListenAddr:      "",
		AuthToken:       "",
		VmcBlendMode:    "INVALID",
		AsrBinPath:      `assets\asr\sherpa-onnx-offline-websocket-server.exe`,
		AsrModelDir:     `assets\asr\sense-voice`,
		AsrNumThreads:   99,
		AsrVadSilenceMs: 50,
		AsrVadThreshold: 0.9,
		AsrMinSpeechMs:  20,
	}
	custom.Normalize()
	if custom.ListenAddr != "127.0.0.1:25600" || len(custom.AuthToken) != 32 || custom.VmcBlendMode != VmcBlendModeUpperBody {
		t.Fatalf("unexpected normalized BotConfig: %+v", custom)
	}
	if custom.AsrNumThreads != 16 ||
		custom.AsrVadSilenceMs != 250 || custom.AsrVadThreshold != 0.5 || custom.AsrMinSpeechMs != 100 ||
		custom.AsrBinPath != DefaultAsrBinPath() || custom.AsrModelDir != defaultAsrModelDir {
		t.Fatalf("unexpected normalized ASR fields: %+v", custom)
	}

	// Verify opposite-OS default ASR binary path migrates cleanly to the current OS default.
	if runtime.GOOS == "windows" {
		custom.AsrBinPath = defaultAsrBinPathUnix
	} else {
		custom.AsrBinPath = defaultAsrBinPathWindows
	}
	custom.Normalize()
	if custom.AsrBinPath != DefaultAsrBinPath() {
		t.Fatalf("opposite-OS AsrBinPath = %q, want %q", custom.AsrBinPath, DefaultAsrBinPath())
	}

	custom.AsrVadThreshold = 0.001
	custom.AsrMinSpeechMs = 5000
	custom.Normalize()
	if custom.AsrVadThreshold != 0.005 || custom.AsrMinSpeechMs != 2000 {
		t.Fatalf("unexpected clamped ASR fields: %+v", custom)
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
	created.AsrEnabled = true
	created.AsrWsUrl = "ws://127.0.0.1:6006"
	created.AsrBinPath = "custom/online.exe"
	created.AsrModelDir = "custom/zipformer"
	created.AsrNumThreads = 4
	created.AsrVadSilenceMs = 850
	created.AsrVadThreshold = 0.045
	created.AsrMinSpeechMs = 360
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
