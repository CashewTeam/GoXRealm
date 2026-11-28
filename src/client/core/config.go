package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vrmlanserver/src/shared/protocol"
)

// ClientProfile represents a single saved player profile (UUID, nickname, last server, saved VRM).
type ClientProfile struct {
	UUID            string `json:"uuid"`
	Name            string `json:"name"`
	LastServerAddr  string `json:"lastServerAddr"`
	AvatarPlainHash string `json:"avatarPlainHash,omitempty"`
	AvatarFileName  string `json:"avatarFileName,omitempty"`
	UpdatedAt       int64  `json:"updatedAt,omitempty"`
}

// ClientConfig is an alias kept for backwards compatibility with callers referencing ClientConfig.
type ClientConfig = ClientProfile

// EmbeddedServerConfig holds settings for the client's built-in VRM server.
type EmbeddedServerConfig struct {
	ServerName         string  `json:"serverName"`
	Port               int     `json:"port"`
	MaxPlayers         int     `json:"maxPlayers"`
	RoomPassword       string  `json:"roomPassword"`
	VoiceMaxDistance   float32 `json:"voiceMaxDistance"`
	EnableLANDiscovery bool    `json:"enableLanDiscovery"`
	AvatarCacheTTLDays int     `json:"avatarCacheTtlDays"`
}

func DefaultEmbeddedServerConfig() EmbeddedServerConfig {
	return EmbeddedServerConfig{
		ServerName:         "VRMLan Embedded",
		Port:               25545,
		MaxPlayers:         32,
		EnableLANDiscovery: true,
		AvatarCacheTTLDays: 7,
	}
}

func (c *EmbeddedServerConfig) Normalize() {
	def := DefaultEmbeddedServerConfig()
	c.ServerName = strings.TrimSpace(c.ServerName)
	if c.ServerName == "" {
		c.ServerName = def.ServerName
	}
	if c.Port < 1 || c.Port > 65535 {
		c.Port = def.Port
	}
	if c.MaxPlayers <= 0 {
		c.MaxPlayers = def.MaxPlayers
	}
	if c.VoiceMaxDistance < 0 {
		c.VoiceMaxDistance = 0
	}
	if c.AvatarCacheTTLDays < 0 {
		c.AvatarCacheTTLDays = 0
	}
}

// ClientProfileStore holds multiple saved player profiles, tracks the last selected active UUID,
// and persists optional embedded server configuration.
type ClientProfileStore struct {
	ActiveUUID     string                `json:"activeUuid"`
	Profiles       []ClientProfile       `json:"profiles"`
	EmbeddedServer *EmbeddedServerConfig `json:"embeddedServer,omitempty"`
}

func DefaultClientProfile() ClientProfile {
	return ClientProfile{
		UUID:           protocol.NewUUIDv4(),
		Name:           fmt.Sprintf("Player-%03d", 100+rand.IntN(900)),
		LastServerAddr: "127.0.0.1:25545",
		UpdatedAt:      time.Now().UnixMilli(),
	}
}

func DefaultClientConfig() ClientConfig {
	return DefaultClientProfile()
}

func (c *ClientProfile) Normalize() {
	c.UUID = protocol.NormalizeUUID(c.UUID)
	if c.UUID == "" {
		c.UUID = protocol.NewUUIDv4()
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		c.Name = fmt.Sprintf("Player-%03d", 100+rand.IntN(900))
	}
	c.LastServerAddr = strings.TrimSpace(c.LastServerAddr)
	if c.LastServerAddr == "" {
		c.LastServerAddr = "127.0.0.1:25545"
	}
	c.AvatarPlainHash = strings.ToLower(strings.TrimSpace(c.AvatarPlainHash))
	if c.AvatarPlainHash != "" && !IsValidSHA256(c.AvatarPlainHash) {
		c.AvatarPlainHash = ""
		c.AvatarFileName = ""
	}
	if c.UpdatedAt == 0 {
		c.UpdatedAt = time.Now().UnixMilli()
	}
}

func (s *ClientProfileStore) Normalize() {
	seen := make(map[string]struct{}, len(s.Profiles))
	cleaned := make([]ClientProfile, 0, len(s.Profiles))
	for _, p := range s.Profiles {
		p.Normalize()
		if _, dup := seen[p.UUID]; dup {
			continue
		}
		seen[p.UUID] = struct{}{}
		cleaned = append(cleaned, p)
	}
	if len(cleaned) == 0 {
		cleaned = append(cleaned, DefaultClientProfile())
	}
	s.Profiles = cleaned

	s.ActiveUUID = protocol.NormalizeUUID(s.ActiveUUID)
	if _, ok := seen[s.ActiveUUID]; !ok {
		s.ActiveUUID = s.Profiles[0].UUID
	}

	if s.EmbeddedServer == nil {
		def := DefaultEmbeddedServerConfig()
		s.EmbeddedServer = &def
	} else {
		s.EmbeddedServer.Normalize()
	}
}

func (s *ClientProfileStore) FindIndex(uuid string) int {
	u := protocol.NormalizeUUID(uuid)
	for i := range s.Profiles {
		if s.Profiles[i].UUID == u {
			return i
		}
	}
	return -1
}

func (s *ClientProfileStore) ActiveProfile() ClientProfile {
	s.Normalize()
	if idx := s.FindIndex(s.ActiveUUID); idx >= 0 {
		return s.Profiles[idx]
	}
	return s.Profiles[0]
}

// CreateProfile appends a new profile with a fresh UUIDv4 and marks it active.
func (s *ClientProfileStore) CreateProfile(name string) ClientProfile {
	p := DefaultClientProfile()
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		p.Name = trimmed
	}
	p.Normalize()
	s.Profiles = append(s.Profiles, p)
	s.ActiveUUID = p.UUID
	return p
}

// SelectProfile sets ActiveUUID if uuid exists.
func (s *ClientProfileStore) SelectProfile(uuid string) (ClientProfile, bool) {
	idx := s.FindIndex(uuid)
	if idx < 0 {
		return ClientProfile{}, false
	}
	s.ActiveUUID = s.Profiles[idx].UUID
	return s.Profiles[idx], true
}

// UpsertProfile updates an existing profile by UUID (or adds it) and updates UpdatedAt.
func (s *ClientProfileStore) UpsertProfile(p ClientProfile) ClientProfile {
	p.Normalize()
	p.UpdatedAt = time.Now().UnixMilli()
	if idx := s.FindIndex(p.UUID); idx >= 0 {
		s.Profiles[idx] = p
	} else {
		s.Profiles = append(s.Profiles, p)
	}
	return p
}

// DeleteProfile removes the profile matching uuid. If the last profile is deleted,
// a fresh default profile is automatically created so the store is never empty.
func (s *ClientProfileStore) DeleteProfile(uuid string) bool {
	idx := s.FindIndex(uuid)
	if idx < 0 {
		return false
	}
	s.Profiles = append(s.Profiles[:idx], s.Profiles[idx+1:]...)
	if len(s.Profiles) == 0 {
		fresh := DefaultClientProfile()
		s.Profiles = []ClientProfile{fresh}
		s.ActiveUUID = fresh.UUID
		return true
	}
	if s.ActiveUUID == protocol.NormalizeUUID(uuid) {
		nextIdx := idx
		if nextIdx >= len(s.Profiles) {
			nextIdx = len(s.Profiles) - 1
		}
		s.ActiveUUID = s.Profiles[nextIdx].UUID
	}
	return true
}

// LoadOrCreateProfileStore loads client_config.json (auto-migrating legacy single-profile files),
// or initializes a new store with one default profile.
func LoadOrCreateProfileStore(path string) (ClientProfileStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			store := ClientProfileStore{}
			store.Normalize()
			if saveErr := SaveProfileStore(path, store); saveErr != nil {
				return store, saveErr
			}
			return store, nil
		}
		return ClientProfileStore{}, err
	}

	var store ClientProfileStore
	if err := json.Unmarshal(data, &store); err != nil {
		return ClientProfileStore{}, err
	}

	// Auto-migrate legacy single-profile format: {"uuid":"...","name":"..."}
	if len(store.Profiles) == 0 {
		var legacy ClientProfile
		if err := json.Unmarshal(data, &legacy); err == nil && legacy.UUID != "" {
			legacy.Normalize()
			store.Profiles = []ClientProfile{legacy}
			store.ActiveUUID = legacy.UUID
			store.Normalize()
			_ = SaveProfileStore(path, store)
			return store, nil
		}
	}

	store.Normalize()
	return store, nil
}

func SaveProfileStore(path string, store ClientProfileStore) error {
	store.Normalize()
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// Backwards-compatible single-profile helpers delegating to ClientProfileStore.
func LoadOrCreateClientConfig(path string) (ClientConfig, error) {
	store, err := LoadOrCreateProfileStore(path)
	if err != nil {
		return ClientConfig{}, err
	}
	return store.ActiveProfile(), nil
}

func SaveClientConfig(path string, cfg ClientConfig) error {
	store, err := LoadOrCreateProfileStore(path)
	if err != nil {
		store = ClientProfileStore{}
	}
	saved := store.UpsertProfile(cfg)
	store.ActiveUUID = saved.UUID
	return SaveProfileStore(path, store)
}
