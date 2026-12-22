package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"vrmlanserver/src/shared/protocol"
)

const (
	ServerVersion       = "1.1.1"
	DefaultPort         = 25545
	DefaultListenAddr   = ":25545"
	DefaultMaxPlayers   = 7
	DefaultEmptyRoomTTL = 60 * time.Second
)

// Config holds persistent server configuration (saved as config.json).
type Config struct {
	BrowserAccess        BrowserAccess           `json:"browserAccess"`
	NamePolicyPath       string                  `json:"-"`
	Announcement         protocol.Announcement   `json:"announcement"`
	ServerName           string                  `json:"serverName"`
	ListenAddr           string                  `json:"listenAddr"`
	MaxPlayers           int                     `json:"maxPlayers"`
	DefaultRoomLayout    protocol.RoomLayoutType `json:"defaultRoomLayout"`
	DefaultRoundRadius   float32                 `json:"defaultRoundRadius,omitempty"`
	DefaultRoomWorldType protocol.RoomWorldType  `json:"defaultRoomWorldType,omitempty"`
	RoomPassword         string                  `json:"roomPassword"`
	AdminPassword        string                  `json:"adminPassword,omitempty"`
	AvatarCacheDir       string                  `json:"avatarCacheDir"`
	MaxAvatarBytes       int64                   `json:"maxAvatarBytes"`
	MaxCacheBytes        int64                   `json:"maxCacheBytes"`
	AvatarCacheTTLDays   int                     `json:"avatarCacheTtlDays"` // 0 = never expire; >0 = auto-prune unused files after N days
	HeartbeatTimeoutSec  int                     `json:"heartbeatTimeoutSec"`
	EmptyRoomTTL         time.Duration           `json:"emptyRoomTtl,omitempty"`
	UplinkMbps           int                     `json:"uplinkMbps"`       // Shared upload budget for downloads, 0 disables shaping.
	VoiceMaxDistance     float32                 `json:"voiceMaxDistance"` // 0 = unlimited room-wide voice; >0 = distance culling in meters
	EnableLANDiscovery   bool                    `json:"enableLanDiscovery"`
	AdminUUIDs           []string                `json:"adminUuids,omitempty"`
	TLSCertFile          string                  `json:"tlsCertFile,omitempty"`
	TLSKeyFile           string                  `json:"tlsKeyFile,omitempty"`
	EnableUSDWorlds      bool                    `json:"enableUsdWorlds,omitempty"`
	WorldCacheDir        string                  `json:"worldCacheDir,omitempty"`
	CoverCacheDir        string                  `json:"coverCacheDir,omitempty"`
	MaxWorldBytes        int64                   `json:"maxWorldBytes,omitempty"`
	RoomsConfigPath      string                  `json:"roomsConfigPath,omitempty"`
	WorldsConfigPath     string                  `json:"worldsConfigPath,omitempty"`
}

func DefaultConfig() Config {
	return Config{
		ServerName:          "GoXRealm Server",
		ListenAddr:          DefaultListenAddr,
		MaxPlayers:          DefaultMaxPlayers,
		DefaultRoomLayout:   protocol.RoomLayoutRound,
		DefaultRoundRadius:  protocol.DefaultRoundRadius,
		RoomPassword:        "",
		AvatarCacheDir:      "./cache/avatars",
		MaxAvatarBytes:      100 * 1024 * 1024,      // 100 MB
		MaxCacheBytes:       2 * 1024 * 1024 * 1024, // 2 GB
		AvatarCacheTTLDays:  7,
		HeartbeatTimeoutSec: 15,
		EmptyRoomTTL:        DefaultEmptyRoomTTL,
		UplinkMbps:          10,
		VoiceMaxDistance:    0,
		EnableLANDiscovery:  true,
	}
}

func (c *Config) Normalize() {
	c.BrowserAccess.normalize()
	def := DefaultConfig()
	if c.ServerName == "" {
		c.ServerName = def.ServerName
	}
	if c.ListenAddr == "" {
		c.ListenAddr = def.ListenAddr
	}
	if c.MaxPlayers <= 0 {
		c.MaxPlayers = def.MaxPlayers
	}
	c.DefaultRoomLayout = protocol.NormalizeRoomLayout(c.DefaultRoomLayout)
	c.DefaultRoundRadius = protocol.NormalizeRoundRadius(c.DefaultRoundRadius)
	c.DefaultRoomWorldType = protocol.NormalizeRoomWorldType(c.DefaultRoomWorldType)
	if c.AvatarCacheDir == "" {
		c.AvatarCacheDir = def.AvatarCacheDir
	}
	if c.WorldCacheDir == "" {
		c.WorldCacheDir = filepath.Join(filepath.Dir(filepath.Clean(c.AvatarCacheDir)), "worlds")
	}
	if c.CoverCacheDir == "" {
		c.CoverCacheDir = filepath.Join(filepath.Dir(filepath.Clean(c.AvatarCacheDir)), "covers")
	}
	if c.MaxWorldBytes <= 0 {
		c.MaxWorldBytes = DefaultMaxWorldBytes
	}
	if c.MaxAvatarBytes <= 0 {
		c.MaxAvatarBytes = def.MaxAvatarBytes
	}
	if c.MaxCacheBytes <= 0 {
		c.MaxCacheBytes = def.MaxCacheBytes
	}
	if c.AvatarCacheTTLDays < 0 {
		c.AvatarCacheTTLDays = 0
	}
	if c.UplinkMbps < 0 || c.UplinkMbps > 10000 {
		c.UplinkMbps = def.UplinkMbps
	}
	if c.HeartbeatTimeoutSec <= 0 {
		c.HeartbeatTimeoutSec = def.HeartbeatTimeoutSec
	}
	if c.EmptyRoomTTL <= 0 {
		c.EmptyRoomTTL = DefaultEmptyRoomTTL
	}
	if len(c.AdminUUIDs) > 0 {
		seen := make(map[string]struct{}, len(c.AdminUUIDs))
		cleaned := make([]string, 0, len(c.AdminUUIDs))
		for _, raw := range c.AdminUUIDs {
			u := protocol.NormalizeUUID(raw)
			if u == "" {
				continue
			}
			if _, dup := seen[u]; dup {
				continue
			}
			seen[u] = struct{}{}
			cleaned = append(cleaned, u)
		}
		c.AdminUUIDs = cleaned
	}
}

// ResolveRelativePaths resolves relative cache, rooms, and TLS paths against the directory
// containing configPath so standalone servers launched via systemd/Docker or macOS .app
// bundles (where cwd may be "/") do not attempt relative reads/writes under "/".
func (c *Config) ResolveRelativePaths(configPath string) {
	baseDir := filepath.Dir(strings.TrimSpace(configPath))
	c.NamePolicyPath = filepath.Join(baseDir, "moderation.json")
	resolvePath := func(p string) string {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return ""
		}
		if runtime.GOOS != "windows" {
			trimmed = strings.ReplaceAll(trimmed, "\\", "/")
		}
		cleaned := filepath.Clean(trimmed)
		if filepath.IsAbs(cleaned) || baseDir == "" || baseDir == "." {
			return cleaned
		}
		return filepath.Join(baseDir, cleaned)
	}

	if strings.TrimSpace(c.AvatarCacheDir) == "" {
		c.AvatarCacheDir = DefaultConfig().AvatarCacheDir
	}
	c.AvatarCacheDir = resolvePath(c.AvatarCacheDir)
	if strings.TrimSpace(c.WorldCacheDir) != "" {
		c.WorldCacheDir = resolvePath(c.WorldCacheDir)
	}
	if strings.TrimSpace(c.CoverCacheDir) != "" {
		c.CoverCacheDir = resolvePath(c.CoverCacheDir)
	}
	if strings.TrimSpace(c.RoomsConfigPath) == "" {
		c.RoomsConfigPath = DefaultRoomsConfigPath(configPath)
	} else {
		c.RoomsConfigPath = resolvePath(c.RoomsConfigPath)
	}
	if strings.TrimSpace(c.WorldsConfigPath) == "" {
		c.WorldsConfigPath = DefaultWorldsConfigPath(configPath)
	} else {
		c.WorldsConfigPath = resolvePath(c.WorldsConfigPath)
	}
	if strings.TrimSpace(c.TLSCertFile) != "" {
		c.TLSCertFile = resolvePath(c.TLSCertFile)
	}
	if strings.TrimSpace(c.TLSKeyFile) != "" {
		c.TLSKeyFile = resolvePath(c.TLSKeyFile)
	}
	c.Normalize()
}

// LoadOrCreateConfig loads config.json if present, or writes DefaultConfig to path.
func LoadOrCreateConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := DefaultConfig()
			cfg.BrowserAccess.normalize()
			if saveErr := SaveConfig(path, cfg); saveErr != nil {
				return cfg, saveErr
			}
			return cfg, nil
		}
		return Config{}, err
	}
	cfg := DefaultConfig()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	cfg.Normalize()
	return cfg, cfg.BrowserAccess.validate()
}

func SaveConfig(path string, cfg Config) error {
	cfg.Normalize()
	if err := cfg.BrowserAccess.validate(); err != nil {
		return err
	}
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
