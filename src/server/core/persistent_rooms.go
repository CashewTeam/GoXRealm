package core

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"vrmlanserver/src/shared/protocol"
)

// PersistentRoomConfig defines a standalone server-configured room saved to disk (rooms.json)
// so custom rooms (including USDZ worlds and room covers) survive server restarts.
type PersistentRoomConfig struct {
	RoomID                  uint32                  `json:"roomId"`
	WorldID                 string                  `json:"worldId,omitempty"`
	Name                    string                  `json:"name"`
	Visibility              protocol.RoomVisibility `json:"visibility,omitempty"`
	InviteCode              string                  `json:"inviteCode,omitempty"`
	CreatorUUID             string                  `json:"creatorUuid,omitempty"`
	CreatorName             string                  `json:"creatorName,omitempty"`
	MaxPlayers              int                     `json:"maxPlayers,omitempty"`
	LayoutType              protocol.RoomLayoutType `json:"layoutType"`
	RoundRadius             float32                 `json:"roundRadius,omitempty"`
	WorldType               protocol.RoomWorldType  `json:"worldType"`
	USDZPath                string                  `json:"usdzPath,omitempty"`
	GLBPath                 string                  `json:"glbPath,omitempty"`
	CoverPath               string                  `json:"coverPath,omitempty"`
	CoverHash               string                  `json:"coverHash,omitempty"`
	WorldAssetHash          string                  `json:"worldAssetHash,omitempty"`
	WorldGlbHash            string                  `json:"worldGlbHash,omitempty"`
	WorldRotationDeg        [3]float32              `json:"worldRotationDeg,omitempty"`
	IsBuiltInDemo           bool                    `json:"isBuiltInDemo,omitempty"`
	DisableCompanionAutoGLB bool                    `json:"-"`
	NonPersistent           bool                    `json:"-"`
}

// NormalizeWorldRotationDeg sanitizes X/Y/Z Euler angles (degrees around the world origin).
func NormalizeWorldRotationDeg(rot [3]float32) [3]float32 {
	var out [3]float32
	for i := 0; i < 3; i++ {
		v := float64(rot[i])
		if math.IsNaN(v) || math.IsInf(v, 0) || v == 0 {
			out[i] = 0
			continue
		}
		if v > 360 || v < -360 {
			v = math.Mod(v, 360)
		}
		if v == 0 {
			out[i] = 0
		} else {
			out[i] = float32(v)
		}
	}
	return out
}

type persistentRoomsFile struct {
	Version int                    `json:"version"`
	Rooms   []PersistentRoomConfig `json:"rooms"`
}

// DefaultRoomsConfigPath returns the sibling rooms.json path next to configPath.
func DefaultRoomsConfigPath(configPath string) string {
	dir := filepath.Dir(strings.TrimSpace(configPath))
	if dir == "" || dir == "." {
		return "rooms.json"
	}
	return filepath.Join(dir, "rooms.json")
}

// LoadPersistentRooms reads persisted room configurations from path.
// Returns an empty slice (and nil error) if path does not exist yet.
func LoadPersistentRooms(path string) ([]PersistentRoomConfig, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, nil
	}
	data, err := os.ReadFile(trimmed)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var f persistentRoomsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	sort.Slice(f.Rooms, func(i, j int) bool {
		return f.Rooms[i].RoomID < f.Rooms[j].RoomID
	})
	return f.Rooms, nil
}

// SavePersistentRooms writes room configurations atomically to path.
func SavePersistentRooms(path string, rooms []PersistentRoomConfig) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("rooms config path is empty")
	}
	dir := filepath.Dir(trimmed)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	sorted := append([]PersistentRoomConfig(nil), rooms...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].RoomID < sorted[j].RoomID
	})

	data, err := json.MarshalIndent(persistentRoomsFile{
		Version: 1,
		Rooms:   sorted,
	}, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".rooms-*.tmp")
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
