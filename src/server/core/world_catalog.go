package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"vrmlanserver/src/shared/protocol"
)

const (
	InviteCodeLength        = 6
	InviteCodeAlphabet      = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	MaxInviteCodeFailsPerMin = 10
)

var (
	ErrWorldNotFound         = errors.New("world not found")
	ErrWorldProtected        = errors.New("内置世界或内置演示世界不可删除")
	ErrPrivateRoomForbidden  = errors.New("该房间为私密房间，非好友需输入联机码加入")
	ErrInvalidInviteCode     = errors.New("联机码无效或房间已关闭")
	ErrInviteCodeRateLimited = errors.New("联机码尝试次数过多，请稍后再试")
)

// WorldConfig defines a persistent world template stored in worlds.json.
type WorldConfig struct {
	WorldID                  string                  `json:"worldId"`
	Name                     string                  `json:"name"`
	Description              string                  `json:"description,omitempty"`
	WorldType                protocol.RoomWorldType  `json:"worldType"`
	BuiltIn                  bool                    `json:"builtIn,omitempty"`
	IsBuiltInDemo            bool                    `json:"isBuiltInDemo,omitempty"`
	AutoCreatePersistentRoom bool                    `json:"autoCreatePersistentRoom,omitempty"`
	DefaultMaxPlayers        int                     `json:"defaultMaxPlayers,omitempty"`
	DefaultLayoutType        protocol.RoomLayoutType `json:"defaultLayoutType,omitempty"`
	DefaultRoundRadius       float32                 `json:"defaultRoundRadius,omitempty"`
	USDZPath                 string                  `json:"usdzPath,omitempty"`
	GLBPath                  string                  `json:"glbPath,omitempty"`
	CoverPath                string                  `json:"coverPath,omitempty"`
	CoverHash                string                  `json:"coverHash,omitempty"`
	WorldAssetHash           string                  `json:"worldAssetHash,omitempty"`
	WorldGlbHash             string                  `json:"worldGlbHash,omitempty"`
	WorldRotationDeg         [3]float32              `json:"worldRotationDeg,omitempty"`
	Order                    int                     `json:"order,omitempty"`
	DisableCompanionAutoGLB  bool                    `json:"-"`
	ClearWorldGlb            bool                    `json:"-"`
	ClearCover               bool                    `json:"-"`
}

// WorldSnapshot is the full world view exposed to desktop management UI and local embedded server controllers.
type WorldSnapshot struct {
	WorldID                  string                  `json:"worldId"`
	Name                     string                  `json:"name"`
	Description              string                  `json:"description,omitempty"`
	WorldType                protocol.RoomWorldType  `json:"worldType"`
	BuiltIn                  bool                    `json:"builtIn,omitempty"`
	IsBuiltInDemo            bool                    `json:"isBuiltInDemo,omitempty"`
	AutoCreatePersistentRoom bool                    `json:"autoCreatePersistentRoom,omitempty"`
	DefaultMaxPlayers        int                     `json:"defaultMaxPlayers,omitempty"`
	DefaultLayoutType        protocol.RoomLayoutType `json:"defaultLayoutType,omitempty"`
	DefaultRoundRadius       float32                 `json:"defaultRoundRadius,omitempty"`
	WorldAssetHash           string                  `json:"worldAssetHash,omitempty"`
	WorldAssetName           string                  `json:"worldAssetName,omitempty"`
	WorldAssetKind           string                  `json:"worldAssetKind,omitempty"`
	WorldAssetScene          string                  `json:"worldAssetScene,omitempty"`
	WorldAssetSize           int64                   `json:"worldAssetSize,omitempty"`
	WorldAssetPlainSize      int64                   `json:"worldAssetPlainSize,omitempty"`
	WorldGlbHash             string                  `json:"worldGlbHash,omitempty"`
	WorldGlbSize             int64                   `json:"worldGlbSize,omitempty"`
	WorldRotationDeg         [3]float32              `json:"worldRotationDeg,omitempty"`
	USDZPath                 string                  `json:"usdzPath,omitempty"`
	GLBPath                  string                  `json:"glbPath,omitempty"`
	CoverHash                string                  `json:"coverHash,omitempty"`
	CoverPath                string                  `json:"coverPath,omitempty"`
	CoverURL                 string                  `json:"coverUrl,omitempty"`
	TotalRoomCount           int                     `json:"totalRoomCount"`
	PublicRoomCount          int                     `json:"publicRoomCount"`
	PrivateRoomCount         int                     `json:"privateRoomCount"`
	OnlinePlayerCount        int                     `json:"onlinePlayerCount"`
	Order                    int                     `json:"order,omitempty"`
}

// WorldEntry is the live in-memory representation of a registered world inside Server.
type WorldEntry struct {
	WorldID                  string
	Name                     string
	Description              string
	WorldType                protocol.RoomWorldType
	BuiltIn                  bool
	IsBuiltInDemo            bool
	AutoCreatePersistentRoom bool
	DefaultMaxPlayers        int
	DefaultLayoutType        protocol.RoomLayoutType
	DefaultRoundRadius       float32
	USDZPath                 string
	GLBPath                  string
	CoverPath                string
	CoverHash                string
	WorldRotationDeg         [3]float32
	WorldMeta                *WorldAssetMeta
	GlbMeta                  *WorldAssetMeta
	Order                    int
}

func BuiltInXRWorldEntry(maxPlayers int, layout protocol.RoomLayoutType, roundRadius float32) *WorldEntry {
	if maxPlayers <= 0 {
		maxPlayers = DefaultMaxPlayers
	}
	return &WorldEntry{
		WorldID:                  protocol.BuiltInXRWorldID,
		Name:                     protocol.BuiltInXRWorldName,
		Description:              "内置空间，支持默认虚拟场景与 XR 混合现实空间自由切换",
		WorldType:                protocol.WorldTypeDefault,
		BuiltIn:                  true,
		IsBuiltInDemo:            false,
		AutoCreatePersistentRoom: false, // Public Lobby #0 is always created under xr_default
		DefaultMaxPlayers:        maxPlayers,
		DefaultLayoutType:        protocol.NormalizeRoomLayout(layout),
		DefaultRoundRadius:       protocol.NormalizeRoundRadius(roundRadius),
		Order:                    0,
	}
}

func (w *WorldEntry) Config() WorldConfig {
	cfg := WorldConfig{
		WorldID:                  w.WorldID,
		Name:                     w.Name,
		Description:              w.Description,
		WorldType:                w.WorldType,
		BuiltIn:                  w.BuiltIn,
		IsBuiltInDemo:            w.IsBuiltInDemo,
		AutoCreatePersistentRoom: w.AutoCreatePersistentRoom,
		DefaultMaxPlayers:        w.DefaultMaxPlayers,
		DefaultLayoutType:        w.DefaultLayoutType,
		DefaultRoundRadius:       protocol.NormalizeRoundRadius(w.DefaultRoundRadius),
		USDZPath:                 w.USDZPath,
		GLBPath:                  w.GLBPath,
		CoverPath:                w.CoverPath,
		CoverHash:                w.CoverHash,
		WorldRotationDeg:         NormalizeWorldRotationDeg(w.WorldRotationDeg),
		Order:                    w.Order,
	}
	if w.WorldMeta != nil {
		cfg.WorldAssetHash = w.WorldMeta.BlobHash
	}
	if w.GlbMeta != nil {
		cfg.WorldGlbHash = w.GlbMeta.BlobHash
	}
	return cfg
}

func (w *WorldEntry) Info(visibleRooms, publicRooms, friendPrivateRooms, onlinePlayers int) protocol.WorldInfo {
	info := protocol.WorldInfo{
		WorldID:                  w.WorldID,
		Name:                     w.Name,
		Description:              w.Description,
		WorldType:                w.WorldType,
		BuiltIn:                  w.BuiltIn,
		IsBuiltInDemo:            w.IsBuiltInDemo,
		AutoCreatePersistentRoom: w.AutoCreatePersistentRoom,
		DefaultMaxPlayers:        w.DefaultMaxPlayers,
		DefaultLayoutType:        w.DefaultLayoutType,
		DefaultRoundRadius:       protocol.NormalizeRoundRadius(w.DefaultRoundRadius),
		CoverHash:                w.CoverHash,
		VisibleRoomCount:         visibleRooms,
		PublicRoomCount:          publicRooms,
		FriendPrivateRoomCount:   friendPrivateRooms,
		OnlinePlayerCount:        onlinePlayers,
	}
	if w.CoverHash != "" {
		info.CoverURL = "/api/v1/covers/" + w.CoverHash
	}
	if w.WorldType == protocol.WorldTypeUSD {
		rot := NormalizeWorldRotationDeg(w.WorldRotationDeg)
		info.WorldRotationDeg = &rot
	}
	if w.WorldMeta != nil {
		info.WorldAssetHash = w.WorldMeta.BlobHash
		info.WorldAssetSize = w.WorldMeta.CipherSize
		info.WorldAssetPlainSize = w.WorldMeta.PlainSize
		info.WorldAssetName = w.WorldMeta.FileName
		info.WorldAssetKind = w.WorldMeta.AssetKind
		info.WorldAssetScene = w.WorldMeta.BundleScene
		if w.WorldMeta.BlobHash != "" {
			info.WorldAssetURL = "/api/v1/worlds/" + w.WorldMeta.BlobHash
		}
	}
	if w.GlbMeta != nil {
		info.WorldGlbHash = w.GlbMeta.BlobHash
		info.WorldGlbSize = w.GlbMeta.CipherSize
	}
	return info
}

func (w *WorldEntry) Snapshot(totalRooms, publicRooms, privateRooms, onlinePlayers int) WorldSnapshot {
	snap := WorldSnapshot{
		WorldID:                  w.WorldID,
		Name:                     w.Name,
		Description:              w.Description,
		WorldType:                w.WorldType,
		BuiltIn:                  w.BuiltIn,
		IsBuiltInDemo:            w.IsBuiltInDemo,
		AutoCreatePersistentRoom: w.AutoCreatePersistentRoom,
		DefaultMaxPlayers:        w.DefaultMaxPlayers,
		DefaultLayoutType:        w.DefaultLayoutType,
		DefaultRoundRadius:       protocol.NormalizeRoundRadius(w.DefaultRoundRadius),
		WorldRotationDeg:         NormalizeWorldRotationDeg(w.WorldRotationDeg),
		USDZPath:                 w.USDZPath,
		GLBPath:                  w.GLBPath,
		CoverHash:                w.CoverHash,
		CoverPath:                w.CoverPath,
		TotalRoomCount:           totalRooms,
		PublicRoomCount:          publicRooms,
		PrivateRoomCount:         privateRooms,
		OnlinePlayerCount:        onlinePlayers,
		Order:                    w.Order,
	}
	if w.CoverHash != "" {
		snap.CoverURL = "/api/v1/covers/" + w.CoverHash
	}
	if w.WorldMeta != nil {
		snap.WorldAssetHash = w.WorldMeta.BlobHash
		snap.WorldAssetName = w.WorldMeta.FileName
		snap.WorldAssetKind = w.WorldMeta.AssetKind
		snap.WorldAssetScene = w.WorldMeta.BundleScene
		snap.WorldAssetSize = w.WorldMeta.CipherSize
		snap.WorldAssetPlainSize = w.WorldMeta.PlainSize
	}
	if w.GlbMeta != nil {
		snap.WorldGlbHash = w.GlbMeta.BlobHash
		snap.WorldGlbSize = w.GlbMeta.CipherSize
	}
	return snap
}

type worldsConfigFile struct {
	Version int           `json:"version"`
	Worlds  []WorldConfig `json:"worlds"`
}

// DefaultWorldsConfigPath returns the sibling worlds.json path next to configPath (or roomsPath).
func DefaultWorldsConfigPath(configPath string) string {
	dir := filepath.Dir(strings.TrimSpace(configPath))
	if dir == "" || dir == "." {
		return "worlds.json"
	}
	return filepath.Join(dir, "worlds.json")
}

// LoadWorldsConfig reads persisted world templates from path.
// Returns (nil, false, nil) if the file does not exist yet.
func LoadWorldsConfig(path string) ([]WorldConfig, bool, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, false, nil
	}
	data, err := os.ReadFile(trimmed)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var f worldsConfigFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, true, err
	}
	sort.SliceStable(f.Worlds, func(i, j int) bool {
		if f.Worlds[i].Order != f.Worlds[j].Order {
			return f.Worlds[i].Order < f.Worlds[j].Order
		}
		return f.Worlds[i].WorldID < f.Worlds[j].WorldID
	})
	return f.Worlds, true, nil
}

// SaveWorldsConfig atomically writes non-built-in world templates to path.
func SaveWorldsConfig(path string, worlds []WorldConfig) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("worlds config path is empty")
	}
	dir := filepath.Dir(trimmed)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	filtered := make([]WorldConfig, 0, len(worlds))
	for _, w := range worlds {
		if w.WorldID == "" || w.WorldID == protocol.BuiltInXRWorldID {
			continue
		}
		filtered = append(filtered, w)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].Order != filtered[j].Order {
			return filtered[i].Order < filtered[j].Order
		}
		return filtered[i].WorldID < filtered[j].WorldID
	})

	data, err := json.MarshalIndent(worldsConfigFile{
		Version: 1,
		Worlds:  filtered,
	}, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".worlds-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, trimmed); err != nil {
		_ = os.Remove(trimmed)
		if err2 := os.Rename(tmpPath, trimmed); err2 != nil {
			_ = os.Remove(tmpPath)
			return err2
		}
	}
	return nil
}

// NormalizeWorldID sanitizes a world identifier into lowercase ASCII [a-z0-9_-].
func NormalizeWorldID(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	lastSep := false
	for _, r := range trimmed {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastSep = false
		} else if r == '_' || r == '-' || unicode.IsSpace(r) {
			if b.Len() > 0 && !lastSep {
				b.WriteByte('_')
				lastSep = true
			}
		}
	}
	out := strings.Trim(b.String(), "_-")
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func generateUniqueWorldID(preferred, name string, existing map[string]*WorldEntry) string {
	if norm := NormalizeWorldID(preferred); norm != "" && norm != protocol.BuiltInXRWorldID {
		if _, dup := existing[norm]; !dup {
			return norm
		}
	}
	base := NormalizeWorldID(name)
	if base == "" || base == protocol.BuiltInXRWorldID {
		base = "world"
	}
	if _, dup := existing[base]; !dup && base != "world" {
		return base
	}
	for i := 0; i < 64; i++ {
		var rnd [4]byte
		_, _ = rand.Read(rnd[:])
		cand := fmt.Sprintf("%s_%s", base, hex.EncodeToString(rnd[:]))
		if len(cand) > 64 {
			cand = cand[:64]
		}
		if _, dup := existing[cand]; !dup {
			return cand
		}
	}
	return fmt.Sprintf("world_%s", protocol.NewUUIDv4()[:8])
}

// NormalizeInviteCode uppercases and strips whitespace/hyphens from a user-entered invite code.
func NormalizeInviteCode(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// GenerateUniqueInviteCode generates a cryptographically random 6-character unambiguous invite code
// that does not collide with any key in used.
func GenerateUniqueInviteCode(used map[string]struct{}) (string, error) {
	max := big.NewInt(int64(len(InviteCodeAlphabet)))
	for attempt := 0; attempt < 64; attempt++ {
		var buf [InviteCodeLength]byte
		for i := 0; i < InviteCodeLength; i++ {
			n, err := rand.Int(rand.Reader, max)
			if err != nil {
				return "", err
			}
			buf[i] = InviteCodeAlphabet[n.Int64()]
		}
		code := string(buf[:])
		if _, exists := used[code]; !exists {
			return code, nil
		}
	}
	return "", errors.New("failed to generate unique invite code")
}

// GenerateSessionToken creates a random 64-char hex bearer token for authenticated HTTP admin operations.
func GenerateSessionToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
