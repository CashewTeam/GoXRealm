package core

import (
	"errors"
	"sort"
	"sync"

	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/protocol"
)

var (
	ErrRoomFull        = errors.New("room is full")
	ErrRoomNotFound    = errors.New("room not found")
	ErrInvalidPassword = errors.New("invalid room password")
)

// Room manages a set of players sharing state, VMC poses, chat, voice, and an E2E room key.
type Room struct {
	ID         uint32
	Name       string
	MaxPlayers int
	Key        []byte

	mu      sync.RWMutex
	players map[uint32]*Player
}

func newRoom(id uint32, name string, maxPlayers int) *Room {
	key, _ := vrmcrypto.GenerateRandomKey()
	return &Room{
		ID:         id,
		Name:       name,
		MaxPlayers: maxPlayers,
		Key:        key,
		players:    make(map[uint32]*Player),
	}
}

func (r *Room) Add(p *Player) ([]protocol.PlayerState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.players) >= r.MaxPlayers {
		return nil, ErrRoomFull
	}
	existing := make([]protocol.PlayerState, 0, len(r.players))
	for _, other := range r.players {
		existing = append(existing, other.State())
	}
	sort.Slice(existing, func(i, j int) bool {
		return existing[i].PlayerID < existing[j].PlayerID
	})
	r.players[p.ID] = p
	return existing, nil
}

func (r *Room) Remove(playerID uint32) (*Player, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.players[playerID]
	if ok {
		delete(r.players, playerID)
	}
	return p, ok
}

func (r *Room) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.players)
}

func (r *Room) Info() protocol.RoomInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return protocol.RoomInfo{
		RoomID:      r.ID,
		Name:        r.Name,
		PlayerCount: len(r.players),
		MaxPlayers:  r.MaxPlayers,
	}
}

func (r *Room) Snapshot() RoomSnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := make([]PlayerSnapshot, 0, len(r.players))
	for _, p := range r.players {
		list = append(list, p.Snapshot())
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].PlayerID < list[j].PlayerID
	})
	return RoomSnapshot{
		RoomID:     r.ID,
		Name:       r.Name,
		MaxPlayers: r.MaxPlayers,
		Players:    list,
	}
}

func (r *Room) Targets(excludeID uint32) []*Player {
	r.mu.RLock()
	defer r.mu.RUnlock()
	targets := make([]*Player, 0, len(r.players))
	for id, p := range r.players {
		if id == excludeID {
			continue
		}
		targets = append(targets, p)
	}
	return targets
}
