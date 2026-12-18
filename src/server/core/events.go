package core

import (
	"sync"
	"sync/atomic"
	"time"

	"vrmlanserver/src/shared/protocol"
)

type EventLevel string

const (
	LevelDebug EventLevel = "debug"
	LevelInfo  EventLevel = "info"
	LevelWarn  EventLevel = "warn"
	LevelError EventLevel = "error"
)

// DebugEvent is emitted by core.Server for CLI logs or MyGo Native UI panels.
type DebugEvent struct {
	Timestamp time.Time  `json:"timestamp"`
	Level     EventLevel `json:"level"`
	Category  string     `json:"category"`
	Message   string     `json:"message"`
}

type ServerStatus struct {
	Running       bool      `json:"running"`
	ServerName    string    `json:"serverName"`
	ListenAddr    string    `json:"listenAddr"`
	StartedAt     time.Time `json:"startedAt"`
	OnlinePlayers int       `json:"onlinePlayers"`
	InRoomPlayers int       `json:"inRoomPlayers"`
	SocialPlayers int       `json:"socialPlayers"`
	RoomCount     int       `json:"roomCount"`
	WorldCount    int       `json:"worldCount"`
	RxPackets     uint64    `json:"rxPackets"`
	TxPackets     uint64    `json:"txPackets"`
	RxBytes       uint64    `json:"rxBytes"`
	TxBytes       uint64    `json:"txBytes"`
	DroppedFrames uint64    `json:"droppedFrames"`
}

type PlayerSnapshot struct {
	PlayerID   uint32              `json:"playerId"`
	UUID       string              `json:"uuid"`
	Name       string              `json:"name"`
	ClientType protocol.ClientType `json:"clientType"`
	IsAdmin    bool                `json:"isAdmin"`
	SeatIndex  int                 `json:"seatIndex"`
	AvatarHash string              `json:"avatarHash"`
	JoinedAt   time.Time           `json:"joinedAt"`
}

type RoomSnapshot struct {
	RoomID              uint32                  `json:"roomId"`
	WorldID             string                  `json:"worldId,omitempty"`
	WorldName           string                  `json:"worldName,omitempty"`
	Name                string                  `json:"name"`
	Visibility          protocol.RoomVisibility `json:"visibility,omitempty"`
	InviteCode          string                  `json:"inviteCode,omitempty"`
	CreatorUUID         string                  `json:"creatorUuid,omitempty"`
	CreatorName         string                  `json:"creatorName,omitempty"`
	LayoutType          protocol.RoomLayoutType `json:"layoutType"`
	RoundRadius         float32                 `json:"roundRadius,omitempty"`
	WorldType           protocol.RoomWorldType  `json:"worldType"`
	WorldOwnerPlayerID  uint32                  `json:"worldOwnerPlayerId,omitempty"`
	WorldAssetHash      string                  `json:"worldAssetHash,omitempty"`
	WorldAssetName      string                  `json:"worldAssetName,omitempty"`
	WorldAssetKind      string                  `json:"worldAssetKind,omitempty"`
	WorldAssetScene     string                  `json:"worldAssetScene,omitempty"`
	WorldAssetSize      int64                   `json:"worldAssetSize,omitempty"`
	WorldAssetPlainSize int64                   `json:"worldAssetPlainSize,omitempty"`
	WorldGlbHash        string                  `json:"worldGlbHash,omitempty"`
	WorldGlbSize        int64                   `json:"worldGlbSize,omitempty"`
	WorldRotationDeg    [3]float32              `json:"worldRotationDeg,omitempty"`
	USDZPath            string                  `json:"usdzPath,omitempty"`
	GLBPath             string                  `json:"glbPath,omitempty"`
	CoverHash           string                  `json:"coverHash,omitempty"`
	CoverPath           string                  `json:"coverPath,omitempty"`
	CoverURL            string                  `json:"coverUrl,omitempty"`
	Persistent          bool                    `json:"persistent,omitempty"`
	IsBuiltInDemo       bool                    `json:"isBuiltInDemo,omitempty"`
	MaxPlayers          int                     `json:"maxPlayers"`
	Players             []PlayerSnapshot        `json:"players"`
}

type eventBus struct {
	mu     sync.RWMutex
	nextID atomic.Uint64
	subs   map[uint64]chan DebugEvent
}

func newEventBus() *eventBus {
	return &eventBus{
		subs: make(map[uint64]chan DebugEvent),
	}
}

func (b *eventBus) Subscribe() (uint64, <-chan DebugEvent) {
	id := b.nextID.Add(1)
	ch := make(chan DebugEvent, 128)
	b.mu.Lock()
	b.subs[id] = ch
	b.mu.Unlock()
	return id, ch
}

func (b *eventBus) Unsubscribe(id uint64) {
	b.mu.Lock()
	if ch, ok := b.subs[id]; ok {
		delete(b.subs, id)
		close(ch)
	}
	b.mu.Unlock()
}

func (b *eventBus) Publish(level EventLevel, category, msg string) {
	ev := DebugEvent{
		Timestamp: time.Now(),
		Level:     level,
		Category:  category,
		Message:   msg,
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.subs {
		select {
		case ch <- ev:
		default:
			// Slow UI subscriber: drop oldest-style by skipping to never stall core.
		}
	}
}
