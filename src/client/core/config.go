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

	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/protocol"
)

// ClientProfile represents a single saved player profile (UUID, nickname, last server, saved VRM).
type ClientProfile struct {
	UUID            string `json:"uuid"`
	Name            string `json:"name"`
	LastServerAddr  string `json:"lastServerAddr"`
	AvatarModelID   string `json:"avatarModelId,omitempty"`
	AvatarPlainHash string `json:"avatarPlainHash,omitempty"`
	AvatarFileName  string `json:"avatarFileName,omitempty"`
	UpdatedAt       int64  `json:"updatedAt,omitempty"`
}

// ClientConfig is an alias kept for backwards compatibility with callers referencing ClientConfig.
type ClientConfig = ClientProfile

// SavedModel represents a VRM model registered in the client's model library.
// Removing a SavedModel only removes this metadata entry and NEVER deletes SourcePath on disk.
type SavedModel struct {
	ID         string `json:"id"`
	Alias      string `json:"alias"`
	FileName   string `json:"fileName"`
	SourcePath string `json:"sourcePath,omitempty"`
	PlainHash  string `json:"plainHash"`
	FileSize   int64  `json:"fileSize,omitempty"`
	AddedAt    int64  `json:"addedAt,omitempty"`
}

func DefaultModelAlias(fileName string) string {
	base := filepath.Base(strings.TrimSpace(fileName))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "未命名模型"
	}
	ext := filepath.Ext(base)
	if strings.EqualFold(ext, ".vrm") && len(base) > len(ext) {
		return base[:len(base)-len(ext)]
	}
	return base
}

func (m *SavedModel) Normalize() {
	m.ID = protocol.NormalizeUUID(m.ID)
	if m.ID == "" {
		m.ID = protocol.NewUUIDv4()
	}
	m.SourcePath = strings.TrimSpace(m.SourcePath)
	m.FileName = strings.TrimSpace(m.FileName)
	if m.FileName == "" && m.SourcePath != "" {
		m.FileName = filepath.Base(m.SourcePath)
	}
	if m.FileName == "" {
		m.FileName = "avatar.vrm"
	}
	m.Alias = strings.TrimSpace(m.Alias)
	if m.Alias == "" {
		m.Alias = DefaultModelAlias(m.FileName)
	}
	m.PlainHash = strings.ToLower(strings.TrimSpace(m.PlainHash))
	if !IsValidSHA256(m.PlainHash) {
		m.PlainHash = ""
	}
	if m.AddedAt == 0 {
		m.AddedAt = time.Now().UnixMilli()
	}
}

// SavedServer represents a bookmarked server entry in the server manager.
type SavedServer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Password    string `json:"password,omitempty"`
	AutoConnect bool   `json:"autoConnect"`
	LastSeen    int64  `json:"lastSeen,omitempty"`
	CreatedAt   int64  `json:"createdAt,omitempty"`
}

// FriendEntry stores a favorited friend UUID, nickname, and last known metadata locally.
type FriendEntry struct {
	UUID           string `json:"uuid"`
	Nickname       string `json:"nickname"`
	Note           string `json:"note,omitempty"`
	LastServerAddr string `json:"lastServerAddr,omitempty"`
	AddedAt        int64  `json:"addedAt,omitempty"`
}

func (f *FriendEntry) Normalize() {
	f.UUID = protocol.NormalizeUUID(f.UUID)
	f.Nickname = strings.TrimSpace(f.Nickname)
	if f.Nickname == "" {
		f.Nickname = "Player"
	}
	f.Note = strings.TrimSpace(f.Note)
	f.LastServerAddr = strings.TrimSpace(f.LastServerAddr)
	if f.AddedAt == 0 {
		f.AddedAt = time.Now().UnixMilli()
	}
}

func (s *SavedServer) Normalize() {
	s.ID = protocol.NormalizeUUID(s.ID)
	if s.ID == "" {
		s.ID = protocol.NewUUIDv4()
	}
	s.Host = strings.TrimSpace(s.Host)
	if s.Host == "" {
		s.Host = "127.0.0.1"
	}
	if s.Port < 1 || s.Port > 65535 {
		s.Port = 25545
	}
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		s.Name = fmt.Sprintf("%s:%d", s.Host, s.Port)
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = time.Now().UnixMilli()
	}
}

// EmbeddedServerConfig holds settings for the client's built-in VRM server.
type EmbeddedServerConfig struct {
	ServerName         string                  `json:"serverName"`
	Port               int                     `json:"port"`
	MaxPlayers         int                     `json:"maxPlayers"`
	DefaultRoomLayout  protocol.RoomLayoutType `json:"defaultRoomLayout"`
	RoomPassword       string                  `json:"roomPassword"`
	AdminPassword      string                  `json:"adminPassword,omitempty"`
	VoiceMaxDistance   float32                 `json:"voiceMaxDistance"`
	EnableLANDiscovery bool                    `json:"enableLanDiscovery"`
	AutoStart          bool                    `json:"autoStart"`
	AvatarCacheTTLDays int                     `json:"avatarCacheTtlDays"`
}

func DefaultEmbeddedServerConfig() EmbeddedServerConfig {
	return EmbeddedServerConfig{
		ServerName:         "GoXRealm Embedded",
		Port:               25545,
		MaxPlayers:         7,
		DefaultRoomLayout:  protocol.RoomLayoutRound,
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
	c.DefaultRoomLayout = protocol.NormalizeRoomLayout(c.DefaultRoomLayout)
	if c.VoiceMaxDistance < 0 {
		c.VoiceMaxDistance = 0
	}
	if c.AvatarCacheTTLDays < 0 {
		c.AvatarCacheTTLDays = 0
	}
}

// NormalizeCameraMode normalizes persisted camera perspective preferences ("first" or "third").
func NormalizeCameraMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "first") {
		return "first"
	}
	return "third"
}

// ClientProfileStore holds multiple saved player profiles, tracks the last selected active UUID,
// manages the registered VRM model library and saved servers, and persists optional embedded server configuration.
type ClientProfileStore struct {
	ConfigVersion         int                   `json:"configVersion,omitempty"`
	ActiveUUID            string                `json:"activeUuid"`
	Profiles              []ClientProfile       `json:"profiles"`
	Models                []SavedModel          `json:"models,omitempty"`
	DisabledPublicServers []string              `json:"disabledPublicServers,omitempty"`
	Servers               []SavedServer         `json:"servers,omitempty"`
	Friends               []FriendEntry         `json:"friends,omitempty"`
	EmbeddedServer        *EmbeddedServerConfig `json:"embeddedServer,omitempty"`
	CameraMode            string                `json:"cameraMode,omitempty"`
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
	if moderation.Validate(moderation.Nickname, c.Name) != nil {
		c.Name = "玩家"
	}
	if c.Name == "" {
		c.Name = fmt.Sprintf("Player-%03d", 100+rand.IntN(900))
	}
	c.LastServerAddr = strings.TrimSpace(c.LastServerAddr)
	if c.LastServerAddr == "" {
		c.LastServerAddr = "127.0.0.1:25545"
	}
	c.AvatarModelID = protocol.NormalizeUUID(c.AvatarModelID)
	c.AvatarPlainHash = strings.ToLower(strings.TrimSpace(c.AvatarPlainHash))
	if c.AvatarPlainHash != "" && !IsValidSHA256(c.AvatarPlainHash) {
		c.AvatarPlainHash = ""
		c.AvatarFileName = ""
		c.AvatarModelID = ""
	}
	if c.UpdatedAt == 0 {
		c.UpdatedAt = time.Now().UnixMilli()
	}
}

func (s *ClientProfileStore) Normalize() {
	seenModels := make(map[string]struct{}, len(s.Models))
	seenHashes := make(map[string]int, len(s.Models))
	cleanedModels := make([]SavedModel, 0, len(s.Models))
	for _, m := range s.Models {
		m.Normalize()
		if m.PlainHash == "" {
			continue
		}
		if _, dupID := seenModels[m.ID]; dupID {
			continue
		}
		if prevIdx, dupHash := seenHashes[m.PlainHash]; dupHash {
			// Preserve existing alias, fill SourcePath if missing
			if cleanedModels[prevIdx].SourcePath == "" && m.SourcePath != "" {
				cleanedModels[prevIdx].SourcePath = m.SourcePath
			}
			continue
		}
		seenModels[m.ID] = struct{}{}
		seenHashes[m.PlainHash] = len(cleanedModels)
		cleanedModels = append(cleanedModels, m)
	}
	s.Models = cleanedModels

	seen := make(map[string]struct{}, len(s.Profiles))
	cleaned := make([]ClientProfile, 0, len(s.Profiles))
	for _, p := range s.Profiles {
		p.Normalize()
		if _, dup := seen[p.UUID]; dup {
			continue
		}
		// Migrate or synchronize profile's bound avatar against model library
		if p.AvatarModelID != "" {
			if idx := s.FindModelIndex(p.AvatarModelID); idx >= 0 {
				m := s.Models[idx]
				p.AvatarPlainHash = m.PlainHash
				p.AvatarFileName = m.FileName
			} else {
				p.AvatarModelID = ""
			}
		}
		if p.AvatarModelID == "" && p.AvatarPlainHash != "" {
			if idx := s.FindModelByPlainHash(p.AvatarPlainHash); idx >= 0 {
				p.AvatarModelID = s.Models[idx].ID
			} else {
				migrated := SavedModel{
					ID:        protocol.NewUUIDv4(),
					Alias:     DefaultModelAlias(p.AvatarFileName),
					FileName:  p.AvatarFileName,
					PlainHash: p.AvatarPlainHash,
				}
				migrated.Normalize()
				s.Models = append(s.Models, migrated)
				p.AvatarModelID = migrated.ID
			}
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

	seenServers := make(map[string]struct{}, len(s.Servers))
	cleanedServers := make([]SavedServer, 0, len(s.Servers))
	for _, srv := range s.Servers {
		srv.Normalize()
		if _, dup := seenServers[srv.ID]; dup {
			continue
		}
		seenServers[srv.ID] = struct{}{}
		cleanedServers = append(cleanedServers, srv)
	}
	s.Servers = cleanedServers

	seenFriends := make(map[string]struct{}, len(s.Friends))
	cleanedFriends := make([]FriendEntry, 0, len(s.Friends))
	for _, fr := range s.Friends {
		fr.Normalize()
		if fr.UUID == "" {
			continue
		}
		if _, dup := seenFriends[fr.UUID]; dup {
			continue
		}
		seenFriends[fr.UUID] = struct{}{}
		cleanedFriends = append(cleanedFriends, fr)
	}
	s.Friends = cleanedFriends
	s.CameraMode = NormalizeCameraMode(s.CameraMode)
}

func (s *ClientProfileStore) FindFriendIndex(uuid string) int {
	norm := protocol.NormalizeUUID(uuid)
	if norm == "" {
		return -1
	}
	for i := range s.Friends {
		if s.Friends[i].UUID == norm {
			return i
		}
	}
	return -1
}

func (s *ClientProfileStore) UpsertFriend(f FriendEntry) (FriendEntry, bool) {
	f.Normalize()
	if f.UUID == "" {
		return FriendEntry{}, false
	}
	if idx := s.FindFriendIndex(f.UUID); idx >= 0 {
		existing := s.Friends[idx]
		if existing.AddedAt > 0 {
			f.AddedAt = existing.AddedAt
		}
		if f.Nickname == "Player" && existing.Nickname != "" {
			f.Nickname = existing.Nickname
		}
		if f.Note == "" {
			f.Note = existing.Note
		}
		if f.LastServerAddr == "" {
			f.LastServerAddr = existing.LastServerAddr
		}
		s.Friends[idx] = f
		return f, true
	}
	s.Friends = append(s.Friends, f)
	return f, true
}

func (s *ClientProfileStore) RemoveFriend(uuid string) bool {
	idx := s.FindFriendIndex(uuid)
	if idx < 0 {
		return false
	}
	s.Friends = append(s.Friends[:idx], s.Friends[idx+1:]...)
	return true
}

func (s *ClientProfileStore) FriendUUIDs() []string {
	out := make([]string, 0, len(s.Friends))
	for _, fr := range s.Friends {
		if fr.UUID != "" {
			out = append(out, fr.UUID)
		}
	}
	return out
}

func (s *ClientProfileStore) FindServerIndex(id string) int {
	norm := protocol.NormalizeUUID(id)
	if norm == "" {
		return -1
	}
	for i := range s.Servers {
		if s.Servers[i].ID == norm {
			return i
		}
	}
	return -1
}

// UpsertServer creates or updates a SavedServer entry in the store.
func (s *ClientProfileStore) UpsertServer(srv SavedServer) SavedServer {
	srv.Normalize()
	if idx := s.FindServerIndex(srv.ID); idx >= 0 {
		if s.Servers[idx].CreatedAt > 0 {
			srv.CreatedAt = s.Servers[idx].CreatedAt
		}
		s.Servers[idx] = srv
		return srv
	}
	s.Servers = append(s.Servers, srv)
	return srv
}

// DeleteServer removes a SavedServer by ID.
func (s *ClientProfileStore) DeleteServer(id string) bool {
	idx := s.FindServerIndex(id)
	if idx < 0 {
		return false
	}
	s.Servers = append(s.Servers[:idx], s.Servers[idx+1:]...)
	return true
}

func (s *ClientProfileStore) FindModelIndex(id string) int {
	norm := protocol.NormalizeUUID(id)
	if norm == "" {
		return -1
	}
	for i := range s.Models {
		if s.Models[i].ID == norm {
			return i
		}
	}
	return -1
}

func (s *ClientProfileStore) FindModelByPlainHash(plainHash string) int {
	h := strings.ToLower(strings.TrimSpace(plainHash))
	if !IsValidSHA256(h) {
		return -1
	}
	for i := range s.Models {
		if s.Models[i].PlainHash == h {
			return i
		}
	}
	return -1
}

// UpsertModel registers or updates a SavedModel (deduplicating by PlainHash or ID).
func (s *ClientProfileStore) UpsertModel(m SavedModel) SavedModel {
	m.Normalize()
	if m.PlainHash == "" {
		return m
	}
	if idx := s.FindModelIndex(m.ID); idx >= 0 {
		if m.Alias == "" {
			m.Alias = s.Models[idx].Alias
		}
		if m.AddedAt == 0 {
			m.AddedAt = s.Models[idx].AddedAt
		}
		s.Models[idx] = m
		return m
	}
	if idx := s.FindModelByPlainHash(m.PlainHash); idx >= 0 {
		existing := s.Models[idx]
		if existing.Alias != "" && strings.TrimSpace(m.Alias) == DefaultModelAlias(m.FileName) {
			// Keep user's custom alias when re-picking the same model file
			m.Alias = existing.Alias
		}
		m.ID = existing.ID
		if m.SourcePath == "" {
			m.SourcePath = existing.SourcePath
		}
		if m.FileSize == 0 {
			m.FileSize = existing.FileSize
		}
		m.AddedAt = existing.AddedAt
		s.Models[idx] = m
		return m
	}
	s.Models = append(s.Models, m)
	return m
}

func (s *ClientProfileStore) RenameModel(id, alias string) (SavedModel, bool) {
	idx := s.FindModelIndex(id)
	if idx < 0 {
		return SavedModel{}, false
	}
	trimmed := strings.TrimSpace(alias)
	if trimmed == "" {
		trimmed = DefaultModelAlias(s.Models[idx].FileName)
	}
	s.Models[idx].Alias = trimmed
	return s.Models[idx], true
}

func (s *ClientProfileStore) RelocateModel(id, sourcePath, fileName, plainHash string, fileSize int64) (SavedModel, bool) {
	idx := s.FindModelIndex(id)
	if idx < 0 {
		return SavedModel{}, false
	}
	m := s.Models[idx]
	m.SourcePath = strings.TrimSpace(sourcePath)
	if strings.TrimSpace(fileName) != "" {
		m.FileName = strings.TrimSpace(fileName)
	}
	if h := strings.ToLower(strings.TrimSpace(plainHash)); IsValidSHA256(h) {
		m.PlainHash = h
	}
	if fileSize > 0 {
		m.FileSize = fileSize
	}
	m.Normalize()
	s.Models[idx] = m
	for pi := range s.Profiles {
		if s.Profiles[pi].AvatarModelID == m.ID {
			s.Profiles[pi].AvatarPlainHash = m.PlainHash
			s.Profiles[pi].AvatarFileName = m.FileName
		}
	}
	return m, true
}

// RemoveModel removes ONLY the model entry from client_config.json and clears profile
// references to it. It NEVER deletes any file on disk.
func (s *ClientProfileStore) RemoveModel(id string) (SavedModel, bool) {
	idx := s.FindModelIndex(id)
	if idx < 0 {
		return SavedModel{}, false
	}
	removed := s.Models[idx]
	s.Models = append(s.Models[:idx], s.Models[idx+1:]...)
	for i := range s.Profiles {
		if s.Profiles[i].AvatarModelID == removed.ID {
			s.Profiles[i].AvatarModelID = ""
			s.Profiles[i].AvatarPlainHash = ""
			s.Profiles[i].AvatarFileName = ""
		}
	}
	return removed, true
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
	return LoadOrCreateProfileStoreWithDefaults(path, "", true)
}

// LoadOrCreateProfileStoreWithDefaults applies first-run choices only to a
// missing store. An upgrade or second window must keep the existing identity.
func LoadOrCreateProfileStoreWithDefaults(path, initialName string, addLocalServer bool) (ClientProfileStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			store := ClientProfileStore{ConfigVersion: 2}
			store.CreateProfile(initialName)
			if addLocalServer {
				store.Servers = []SavedServer{{
					Name:        "本地服务器",
					Host:        "127.0.0.1",
					Port:        25545,
					AutoConnect: true,
				}}
			}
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

	if store.ConfigVersion < 2 {
		for i := range store.Servers {
			store.Servers[i].AutoConnect = true
		}
		store.ConfigVersion = 2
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
