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
	ErrSeatOccupied    = errors.New("seat is already occupied")
	ErrInvalidSeat     = errors.New("invalid seat index")
)

// Room manages a set of players sharing state, seat assignments, VMC poses, chat, voice, and an E2E room key.
type Room struct {
	ID         uint32
	Name       string
	MaxPlayers int
	Key        []byte

	mu         sync.RWMutex
	layoutType protocol.RoomLayoutType
	players    map[uint32]*Player
	seats      map[int]uint32 // 1-based SeatIndex -> PlayerID
}

func newRoom(id uint32, name string, maxPlayers int, layoutType protocol.RoomLayoutType) *Room {
	key, _ := vrmcrypto.GenerateRandomKey()
	return &Room{
		ID:         id,
		Name:       name,
		MaxPlayers: maxPlayers,
		Key:        key,
		layoutType: protocol.NormalizeRoomLayout(layoutType),
		players:    make(map[uint32]*Player),
		seats:      make(map[int]uint32),
	}
}

func (r *Room) LayoutType() protocol.RoomLayoutType {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.layoutType
}

// Add assigns the smallest free seat index (>= 1), sets the player's authoritative
// initial Transform, and returns existing room members along with the assigned seat and spawn pose.
func (r *Room) Add(p *Player) ([]protocol.PlayerState, int, protocol.Transform, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.players) >= r.MaxPlayers {
		return nil, 0, protocol.DefaultTransform(), ErrRoomFull
	}

	seatIndex := 1
	for seatIndex <= r.MaxPlayers {
		if _, taken := r.seats[seatIndex]; !taken {
			break
		}
		seatIndex++
	}
	if seatIndex > r.MaxPlayers {
		return nil, 0, protocol.DefaultTransform(), ErrRoomFull
	}

	existing := make([]protocol.PlayerState, 0, len(r.players))
	for _, other := range r.players {
		existing = append(existing, other.State())
	}
	sort.Slice(existing, func(i, j int) bool {
		return existing[i].PlayerID < existing[j].PlayerID
	})

	spawnTf := protocol.ComputeSeatTransform(r.layoutType, seatIndex)
	p.SetSeat(seatIndex, spawnTf)
	r.seats[seatIndex] = p.ID
	r.players[p.ID] = p
	return existing, seatIndex, spawnTf, nil
}

func (r *Room) Remove(playerID uint32) (*Player, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.players[playerID]
	if ok {
		seat := p.SeatIndex()
		if occupant, has := r.seats[seat]; has && occupant == playerID {
			delete(r.seats, seat)
		}
		delete(r.players, playerID)
	}
	return p, ok
}

// SelectSeat moves playerID into targetSeat (1..MaxPlayers) if it is unoccupied,
// updates their authoritative transform to that seat, and returns the new seat Transform.
func (r *Room) SelectSeat(playerID uint32, targetSeat int) (protocol.Transform, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.players[playerID]
	if !ok {
		return protocol.DefaultTransform(), errors.New("player not in room")
	}
	if targetSeat < 1 || targetSeat > r.MaxPlayers {
		return protocol.DefaultTransform(), ErrInvalidSeat
	}
	if occupant, taken := r.seats[targetSeat]; taken && occupant != playerID {
		return protocol.DefaultTransform(), ErrSeatOccupied
	}

	oldSeat := p.SeatIndex()
	if oldSeat != targetSeat {
		if occupant, has := r.seats[oldSeat]; has && occupant == playerID {
			delete(r.seats, oldSeat)
		}
		r.seats[targetSeat] = playerID
	}

	tf := protocol.ComputeSeatTransform(r.layoutType, targetSeat)
	p.SetSeat(targetSeat, tf)
	return tf, nil
}

// SetLayout changes the room seating layout and recomputes authoritative seat Transforms for all members.
func (r *Room) SetLayout(layoutType protocol.RoomLayoutType) []protocol.PlayerSeatAssignment {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.layoutType = protocol.NormalizeRoomLayout(layoutType)

	assignments := make([]protocol.PlayerSeatAssignment, 0, len(r.players))
	for _, p := range r.players {
		seat := p.SeatIndex()
		if seat < 1 {
			seat = 1
		}
		tf := protocol.ComputeSeatTransform(r.layoutType, seat)
		p.SetSeat(seat, tf)
		assignments = append(assignments, protocol.PlayerSeatAssignment{
			PlayerID:  p.ID,
			SeatIndex: seat,
			Transform: tf,
		})
	}
	sort.Slice(assignments, func(i, j int) bool {
		return assignments[i].SeatIndex < assignments[j].SeatIndex
	})
	return assignments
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
		LayoutType:  r.layoutType,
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
		LayoutType: r.layoutType,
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
