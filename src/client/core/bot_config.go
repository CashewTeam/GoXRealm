package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	VmcBlendModeUpperBody = "upper_body"
	VmcBlendModeFull      = "full"

	defaultAsrBinPathWindows = "assets/asr/sherpa-onnx-online-websocket-server.exe"
	defaultAsrBinPathUnix    = "assets/asr/sherpa-onnx-online-websocket-server"
	defaultAsrModelDir       = "assets/asr/streaming-zipformer-zh-en"
	legacyOfflineAsrBinWin   = "assets/asr/sherpa-onnx-offline-websocket-server.exe"
	legacyOfflineAsrBinUnix  = "assets/asr/sherpa-onnx-offline-websocket-server"
	legacyOfflineModelDir    = "assets/asr/sense-voice"
	defaultAsrVadThreshold   = 0.020
	defaultAsrMinSpeechMs    = 200
)

// DefaultAsrBinPath returns the platform-appropriate default sherpa-onnx streaming server binary path.
func DefaultAsrBinPath() string {
	if runtime.GOOS == "windows" {
		return defaultAsrBinPathWindows
	}
	return defaultAsrBinPathUnix
}

func normalizeSlashPath(p string) string {
	return strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
}

// BotConfig stores automation settings for the desktop Bot / AI Agent hosting mode.
// Persisted in an independent bot_config.json file so normal desktop profiles never collide.
type BotConfig struct {
	ListenAddr      string  `json:"listenAddr"`
	AuthToken       string  `json:"authToken"`
	VmcUdpEnabled   bool    `json:"vmcUdpEnabled"`
	VmcUdpAddr      string  `json:"vmcUdpAddr"`
	VmcBlendMode    string  `json:"vmcBlendMode"`
	MuteOutputAudio bool    `json:"muteOutputAudio"`
	LowPowerRender  bool    `json:"lowPowerRender"`
	AsrEnabled      bool    `json:"asrEnabled"`
	AsrWsUrl        string  `json:"asrWsUrl"`
	AsrBinPath      string  `json:"asrBinPath"`
	AsrModelDir     string  `json:"asrModelDir"`
	AsrNumThreads   int     `json:"asrNumThreads"`
	AsrVadSilenceMs int     `json:"asrVadSilenceMs"`
	AsrVadThreshold float64 `json:"asrVadThreshold"`
	AsrMinSpeechMs  int     `json:"asrMinSpeechMs"`
}

// GenerateBotAuthToken creates a 32-character lowercase hex Bearer token.
func GenerateBotAuthToken() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "vrmbot00000000000000000000000000"
	}
	return hex.EncodeToString(buf[:])
}

func NormalizeVmcBlendMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), VmcBlendModeFull) {
		return VmcBlendModeFull
	}
	return VmcBlendModeUpperBody
}

func DefaultBotConfig() BotConfig {
	return BotConfig{
		ListenAddr:      "127.0.0.1:25600",
		AuthToken:       GenerateBotAuthToken(),
		VmcUdpEnabled:   false,
		VmcUdpAddr:      "127.0.0.1:39539",
		VmcBlendMode:    VmcBlendModeUpperBody,
		MuteOutputAudio: true,
		LowPowerRender:  true,
		AsrEnabled:      false,
		AsrWsUrl:        "",
		AsrBinPath:      DefaultAsrBinPath(),
		AsrModelDir:     defaultAsrModelDir,
		AsrNumThreads:   2,
		AsrVadSilenceMs: 1000,
		AsrVadThreshold: defaultAsrVadThreshold,
		AsrMinSpeechMs:  defaultAsrMinSpeechMs,
	}
}

func (c *BotConfig) Normalize() {
	c.ListenAddr = strings.TrimSpace(c.ListenAddr)
	if c.ListenAddr == "" {
		c.ListenAddr = "127.0.0.1:25600"
	}
	c.AuthToken = strings.TrimSpace(c.AuthToken)
	if c.AuthToken == "" {
		c.AuthToken = GenerateBotAuthToken()
	}
	c.VmcUdpAddr = strings.TrimSpace(c.VmcUdpAddr)
	if c.VmcUdpAddr == "" {
		c.VmcUdpAddr = "127.0.0.1:39539"
	}
	c.VmcBlendMode = NormalizeVmcBlendMode(c.VmcBlendMode)
	c.AsrWsUrl = strings.TrimSpace(c.AsrWsUrl)
	c.AsrBinPath = strings.TrimSpace(c.AsrBinPath)
	slashedBin := normalizeSlashPath(c.AsrBinPath)
	if slashedBin == "" ||
		strings.EqualFold(slashedBin, legacyOfflineAsrBinWin) ||
		strings.EqualFold(slashedBin, legacyOfflineAsrBinUnix) {
		c.AsrBinPath = DefaultAsrBinPath()
	} else if runtime.GOOS != "windows" && strings.EqualFold(slashedBin, defaultAsrBinPathWindows) {
		c.AsrBinPath = defaultAsrBinPathUnix
	} else if runtime.GOOS == "windows" && strings.EqualFold(slashedBin, defaultAsrBinPathUnix) {
		c.AsrBinPath = defaultAsrBinPathWindows
	}
	c.AsrModelDir = strings.TrimSpace(c.AsrModelDir)
	slashedModelDir := normalizeSlashPath(c.AsrModelDir)
	if slashedModelDir == "" || strings.EqualFold(slashedModelDir, legacyOfflineModelDir) {
		c.AsrModelDir = defaultAsrModelDir
	}
	if c.AsrNumThreads <= 0 {
		c.AsrNumThreads = 2
	} else if c.AsrNumThreads > 16 {
		c.AsrNumThreads = 16
	}
	if c.AsrVadSilenceMs <= 0 {
		c.AsrVadSilenceMs = 1000
	} else if c.AsrVadSilenceMs < 250 {
		c.AsrVadSilenceMs = 250
	} else if c.AsrVadSilenceMs > 3000 {
		c.AsrVadSilenceMs = 3000
	}
	if c.AsrVadThreshold <= 0 {
		c.AsrVadThreshold = defaultAsrVadThreshold
	} else if c.AsrVadThreshold < 0.005 {
		c.AsrVadThreshold = 0.005
	} else if c.AsrVadThreshold > 0.5 {
		c.AsrVadThreshold = 0.5
	}
	if c.AsrMinSpeechMs <= 0 {
		c.AsrMinSpeechMs = defaultAsrMinSpeechMs
	} else if c.AsrMinSpeechMs < 100 {
		c.AsrMinSpeechMs = 100
	} else if c.AsrMinSpeechMs > 2000 {
		c.AsrMinSpeechMs = 2000
	}
}

func LoadOrCreateBotConfig(path string) (BotConfig, error) {
	if strings.TrimSpace(path) == "" {
		path = "bot_config.json"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := DefaultBotConfig()
			cfg.Normalize()
			if saveErr := SaveBotConfig(path, cfg); saveErr != nil {
				return cfg, saveErr
			}
			return cfg, nil
		}
		return BotConfig{}, err
	}

	// Fill missing boolean defaults when upgrading partial JSON files.
	cfg := BotConfig{
		MuteOutputAudio: true,
		LowPowerRender:  true,
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return BotConfig{}, err
	}
	prevToken := strings.TrimSpace(cfg.AuthToken)
	cfg.Normalize()
	if prevToken == "" {
		_ = SaveBotConfig(path, cfg)
	}
	return cfg, nil
}

func SaveBotConfig(path string, cfg BotConfig) error {
	if strings.TrimSpace(path) == "" {
		path = "bot_config.json"
	}
	cfg.Normalize()
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
