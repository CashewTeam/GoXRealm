package core

import (
	"sync"
	"time"

	"vrmlanserver/src/shared/protocol"
)

// Sender abstracts the underlying connection (e.g. WebSocket) so core has zero
// transport dependencies and remains trivially embeddable on Android/PICO.
type Sender interface {
	SendText(data []byte) error
	SendBinary(data []byte) bool
	Close(reason string) error
}

// Player represents an active connected player in a room.
// UUID is the persistent player identity; ID is the compact runtime session alias for binary headers.
type Player struct {
	ID         uint32
	UUID       string
	Name       string
	ClientType protocol.ClientType
	JoinedAt   time.Time

	mu              sync.RWMutex
	roomID          uint32
	isAdmin         bool
	worldSubscribed bool
	seatIndex       int
	avatarHash      string
	avatarEncrypted bool
	avatarIV        string
	transform       protocol.Transform
	lastActiveAt    time.Time
	sessionKey      []byte

	sender Sender
}

func newPlayer(id uint32, uuid string, hello protocol.HelloData, roomID uint32, sessionKey []byte, sender Sender) *Player {
	now := time.Now()
	name := hello.Name
	if name == "" {
		name = "Player"
	}
	return &Player{
		ID:              id,
		UUID:            uuid,
		Name:            name,
		ClientType:      hello.ClientType,
		JoinedAt:        now,
		roomID:          roomID,
		worldSubscribed: hello.ClientType != protocol.ClientTypeXR,
		avatarHash:      hello.AvatarHash,
		transform:       protocol.DefaultTransform(),
		lastActiveAt:    now,
		sessionKey:      sessionKey,
		sender:          sender,
	}
}

func (p *Player) RoomID() uint32 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.roomID
}

func (p *Player) SetRoomID(id uint32) {
	p.mu.Lock()
	p.roomID = id
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
}

func (p *Player) IsAdmin() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.isAdmin
}

func (p *Player) SetAdmin(isAdmin bool) {
	p.mu.Lock()
	p.isAdmin = isAdmin
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
}

func (p *Player) WorldSubscribed() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.worldSubscribed
}

func (p *Player) SetWorldSubscribed(subscribed bool) {
	p.mu.Lock()
	p.worldSubscribed = subscribed
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
}

func (p *Player) SeatIndex() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.seatIndex
}

func (p *Player) SetSeat(seatIndex int, tf protocol.Transform) {
	p.mu.Lock()
	p.seatIndex = seatIndex
	p.transform = tf
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
}

func (p *Player) SessionKey() []byte {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.sessionKey
}

func (p *Player) Touch() {
	p.mu.Lock()
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
}

func (p *Player) LastActive() time.Time {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.lastActiveAt
}

func (p *Player) SetTransform(t protocol.Transform) {
	p.mu.Lock()
	p.transform = t
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
}

func (p *Player) SetAvatar(hash string, encrypted bool, iv string) {
	p.mu.Lock()
	p.avatarHash = hash
	p.avatarEncrypted = encrypted
	p.avatarIV = iv
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
}

func (p *Player) State() protocol.PlayerState {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return protocol.PlayerState{
		PlayerID:        p.ID,
		UUID:            p.UUID,
		Name:            p.Name,
		ClientType:      p.ClientType,
		IsAdmin:         p.isAdmin,
		SeatIndex:       p.seatIndex,
		AvatarHash:      p.avatarHash,
		AvatarEncrypted: p.avatarEncrypted,
		AvatarIV:        p.avatarIV,
		Transform:       p.transform,
	}
}

func (p *Player) Snapshot() PlayerSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return PlayerSnapshot{
		PlayerID:   p.ID,
		UUID:       p.UUID,
		Name:       p.Name,
		ClientType: p.ClientType,
		IsAdmin:    p.isAdmin,
		SeatIndex:  p.seatIndex,
		AvatarHash: p.avatarHash,
		JoinedAt:   p.JoinedAt,
	}
}
