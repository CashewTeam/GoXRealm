package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	VmcBlendModeUpperBody = "upper_body"
	VmcBlendModeFull      = "full"
)

// BotConfig stores automation settings for the desktop Bot / AI Agent hosting mode.
// Persisted in an independent bot_config.json file so normal desktop profiles never collide.
type BotConfig struct {
	ListenAddr      string `json:"listenAddr"`
	AuthToken       string `json:"authToken"`
	VmcUdpEnabled   bool   `json:"vmcUdpEnabled"`
	VmcUdpAddr      string `json:"vmcUdpAddr"`
	VmcBlendMode    string `json:"vmcBlendMode"`
	MuteOutputAudio bool   `json:"muteOutputAudio"`
	LowPowerRender  bool   `json:"lowPowerRender"`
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
