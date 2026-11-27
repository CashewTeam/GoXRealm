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
type Player struct {
	ID         uint32
	Name       string
	ClientType protocol.ClientType
	RoomID     uint32
	JoinedAt   time.Time

	mu           sync.RWMutex
	avatarHash   string
	transform    protocol.Transform
	lastActiveAt time.Time

	sender Sender
}

func newPlayer(id uint32, hello protocol.HelloData, roomID uint32, sender Sender) *Player {
	now := time.Now()
	name := hello.Name
	if name == "" {
		name = "Player"
	}
	return &Player{
		ID:           id,
		Name:         name,
		ClientType:   hello.ClientType,
		RoomID:       roomID,
		JoinedAt:     now,
		avatarHash:   hello.AvatarHash,
		transform:    protocol.DefaultTransform(),
		lastActiveAt: now,
		sender:       sender,
	}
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

func (p *Player) SetAvatarHash(hash string) {
	p.mu.Lock()
	p.avatarHash = hash
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
}

func (p *Player) State() protocol.PlayerState {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return protocol.PlayerState{
		PlayerID:   p.ID,
		Name:       p.Name,
		ClientType: p.ClientType,
		AvatarHash: p.avatarHash,
		Transform:  p.transform,
	}
}

func (p *Player) Snapshot() PlayerSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return PlayerSnapshot{
		PlayerID:   p.ID,
		Name:       p.Name,
		ClientType: p.ClientType,
		AvatarHash: p.avatarHash,
		JoinedAt:   p.JoinedAt,
	}
}
