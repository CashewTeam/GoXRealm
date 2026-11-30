package core

import (
	"errors"
	"sort"
	"strings"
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

	mu             sync.RWMutex
	layoutType     protocol.RoomLayoutType
	roundRadius    float32
	worldType      protocol.RoomWorldType
	worldOwnerID   uint32
	worldOwnerName string
	worldAssetHash string
	worldRevision  uint64
	xrMeshes       map[string]protocol.XRMeshChunkData
	worldSyncMu    sync.Mutex // serializes XR mesh mutations, snapshots, and outbound batch ordering
	players        map[uint32]*Player
	seats          map[int]uint32 // 1-based SeatIndex -> PlayerID
}

func newRoom(id uint32, name string, maxPlayers int, layoutType protocol.RoomLayoutType, worldType ...protocol.RoomWorldType) *Room {
	wt := protocol.WorldTypeDefault
	if len(worldType) > 0 {
		wt = protocol.NormalizeRoomWorldType(worldType[0])
	}
	return newRoomWithRadius(id, name, maxPlayers, layoutType, wt, protocol.DefaultRoundRadius)
}

func newRoomWithRadius(id uint32, name string, maxPlayers int, layoutType protocol.RoomLayoutType, worldType protocol.RoomWorldType, roundRadius float32) *Room {
	key, _ := vrmcrypto.GenerateRandomKey()
	return &Room{
		ID:          id,
		Name:        name,
		MaxPlayers:  maxPlayers,
		Key:         key,
		layoutType:  protocol.NormalizeRoomLayout(layoutType),
		roundRadius: protocol.NormalizeRoundRadius(roundRadius),
		worldType:   protocol.NormalizeRoomWorldType(worldType),
		xrMeshes:    make(map[string]protocol.XRMeshChunkData),
		players:     make(map[uint32]*Player),
		seats:       make(map[int]uint32),
	}
}

func (r *Room) LayoutType() protocol.RoomLayoutType {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.layoutType
}

func (r *Room) RoundRadius() float32 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return protocol.NormalizeRoundRadius(r.roundRadius)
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

	spawnTf := protocol.ComputeSeatTransformWithRadius(r.layoutType, seatIndex, r.roundRadius)
	p.SetSeat(seatIndex, spawnTf)
	r.seats[seatIndex] = p.ID
	r.players[p.ID] = p
	return existing, seatIndex, spawnTf, nil
}

func (r *Room) Remove(playerID uint32) (*Player, bool) {
	p, ok, _ := r.RemoveAndCheckWorldOwner(playerID)
	return p, ok
}

// RemoveAndCheckWorldOwner removes playerID and, if they were the active XR world owner,
// clears the owner fields while preserving the room's worldType and last xrPlanes snapshot.
func (r *Room) RemoveAndCheckWorldOwner(playerID uint32) (*Player, bool, *protocol.RoomWorldUpdatedData) {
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
	var worldEv *protocol.RoomWorldUpdatedData
	if r.worldOwnerID == playerID {
		r.worldOwnerID = 0
		r.worldOwnerName = ""
		ev := r.worldStateEventLocked(nil)
		worldEv = &ev
	}
	return p, ok, worldEv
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

	tf := protocol.ComputeSeatTransformWithRadius(r.layoutType, targetSeat, r.roundRadius)
	p.SetSeat(targetSeat, tf)
	return tf, nil
}

// SetLayout changes the room seating layout (and optional roundRadius) and recomputes authoritative seat Transforms for all members.
func (r *Room) SetLayout(layoutType protocol.RoomLayoutType, roundRadius ...float32) []protocol.PlayerSeatAssignment {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.layoutType = protocol.NormalizeRoomLayout(layoutType)
	if len(roundRadius) > 0 && roundRadius[0] > 0 {
		r.roundRadius = protocol.NormalizeRoundRadius(roundRadius[0])
	}
	return r.recomputeSeatsLocked()
}

// ResetSeats recomputes authoritative seat Transforms under the current layout for all members.
func (r *Room) ResetSeats() []protocol.PlayerSeatAssignment {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recomputeSeatsLocked()
}

func (r *Room) recomputeSeatsLocked() []protocol.PlayerSeatAssignment {
	assignments := make([]protocol.PlayerSeatAssignment, 0, len(r.players))
	for _, p := range r.players {
		seat := p.SeatIndex()
		if seat < 1 {
			seat = 1
		}
		tf := protocol.ComputeSeatTransformWithRadius(r.layoutType, seat, r.roundRadius)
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

func (r *Room) WorldType() protocol.RoomWorldType {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.worldType
}

func (r *Room) WorldOwnerID() uint32 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.worldOwnerID
}

func (r *Room) WorldStateEvent(seats []protocol.PlayerSeatAssignment) protocol.RoomWorldUpdatedData {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.worldStateEventLocked(seats)
}

func (r *Room) worldStateEventLocked(seats []protocol.PlayerSeatAssignment) protocol.RoomWorldUpdatedData {
	return protocol.RoomWorldUpdatedData{
		RoomID:             r.ID,
		WorldType:          r.worldType,
		WorldOwnerPlayerID: r.worldOwnerID,
		WorldOwnerName:     r.worldOwnerName,
		WorldAssetHash:     r.worldAssetHash,
		Seats:              seats,
	}
}

func (r *Room) SetWorldType(wt protocol.RoomWorldType, assetHash string) protocol.RoomWorldUpdatedData {
	r.mu.Lock()
	defer r.mu.Unlock()
	normalized := protocol.NormalizeRoomWorldType(wt)
	r.worldType = normalized
	r.worldOwnerID = 0
	r.worldOwnerName = ""
	r.worldRevision = 0
	if normalized == protocol.WorldTypeUSD {
		r.worldAssetHash = strings.TrimSpace(assetHash)
	} else {
		r.worldAssetHash = ""
	}
	if normalized != protocol.WorldTypeXR {
		r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
	}
	return r.worldStateEventLocked(nil)
}

func (r *Room) TakeoverXRWorld(p *Player) protocol.RoomWorldUpdatedData {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.worldType = protocol.WorldTypeXR
	r.worldOwnerID = p.ID
	r.worldOwnerName = p.Name
	r.worldAssetHash = ""
	r.worldRevision = 0
	return r.worldStateEventLocked(nil)
}

// ReleaseXRWorld clears the current XR world owner while keeping worldType and cached XR snapshot intact.
func (r *Room) ReleaseXRWorld(playerID uint32, force bool) (protocol.RoomWorldUpdatedData, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.worldOwnerID == 0 {
		return protocol.RoomWorldUpdatedData{}, false
	}
	if !force && r.worldOwnerID != playerID {
		return protocol.RoomWorldUpdatedData{}, false
	}
	r.worldOwnerID = 0
	r.worldOwnerName = ""
	return r.worldStateEventLocked(nil), true
}

func (r *Room) ResetWorldState() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.worldType = protocol.WorldTypeDefault
	r.worldOwnerID = 0
	r.worldOwnerName = ""
	r.worldAssetHash = ""
	r.worldRevision = 0
	r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
}

func cleanTrimmedIDs[V any](ids []string, target map[string]V) []string {
	if len(ids) == 0 {
		return nil
	}
	cleaned := make([]string, 0, len(ids))
	for _, id := range ids {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		delete(target, trimmed)
		cleaned = append(cleaned, trimmed)
	}
	return cleaned
}

type XRWorldSyncApplyStats struct {
	DroppedInvalid  int
	DroppedCapacity int
	CachedCount     int
}

func (r *Room) ApplyXRWorldSync(ownerID uint32, sync protocol.XRWorldSyncData) (protocol.XRWorldSyncData, bool) {
	out, accepted, _ := r.ApplyXRWorldSyncWithStats(ownerID, sync)
	return out, accepted
}

func (r *Room) ApplyXRWorldSyncWithStats(ownerID uint32, sync protocol.XRWorldSyncData) (protocol.XRWorldSyncData, bool, XRWorldSyncApplyStats) {
	var stats XRWorldSyncApplyStats
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.worldType != protocol.WorldTypeXR || r.worldOwnerID == 0 || r.worldOwnerID != ownerID {
		return protocol.XRWorldSyncData{}, false, stats
	}
	if sync.Revision > 0 && sync.Revision < r.worldRevision {
		return protocol.XRWorldSyncData{}, false, stats
	}
	if sync.Revision > 0 {
		r.worldRevision = sync.Revision
	} else {
		r.worldRevision++
		sync.Revision = r.worldRevision
	}

	if sync.Reset {
		r.xrMeshes = make(map[string]protocol.XRMeshChunkData, len(sync.MeshUpserts))
	}
	cleanedRemoved := cleanTrimmedIDs(sync.MeshRemoved, r.xrMeshes)
	var cleanedUpserts []protocol.XRMeshChunkData
	if len(sync.MeshUpserts) > 0 {
		cleanedUpserts = make([]protocol.XRMeshChunkData, 0, len(sync.MeshUpserts))
		for _, raw := range sync.MeshUpserts {
			chunk, ok := protocol.SanitizeXRMeshChunk(raw)
			if !ok {
				stats.DroppedInvalid++
				continue
			}
			if _, exists := r.xrMeshes[chunk.ID]; !exists && len(r.xrMeshes) >= protocol.MaxXRMeshChunksPerRoom {
				stats.DroppedCapacity++
				continue
			}
			r.xrMeshes[chunk.ID] = chunk
			cleanedUpserts = append(cleanedUpserts, chunk)
		}
	}
	stats.CachedCount = len(r.xrMeshes)
	return protocol.XRWorldSyncData{
		RoomID:      r.ID,
		Revision:    sync.Revision,
		Reset:       sync.Reset,
		MeshUpserts: cleanedUpserts,
		MeshRemoved: cleanedRemoved,
	}, true, stats
}

func (r *Room) SnapshotXRWorld() (protocol.RoomWorldType, uint64, []protocol.XRMeshChunkData) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	meshes := make([]protocol.XRMeshChunkData, 0, len(r.xrMeshes))
	for _, m := range r.xrMeshes {
		meshes = append(meshes, m)
	}
	return r.worldType, r.worldRevision, meshes
}

func (r *Room) SubscribedTargets(excludeID uint32) []*Player {
	r.mu.RLock()
	defer r.mu.RUnlock()
	targets := make([]*Player, 0, len(r.players))
	for id, p := range r.players {
		if id == excludeID || !p.WorldSubscribed() {
			continue
		}
		targets = append(targets, p)
	}
	return targets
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
		RoomID:             r.ID,
		Name:               r.Name,
		LayoutType:         r.layoutType,
		RoundRadius:        protocol.NormalizeRoundRadius(r.roundRadius),
		WorldType:          r.worldType,
		WorldOwnerPlayerID: r.worldOwnerID,
		WorldOwnerName:     r.worldOwnerName,
		WorldAssetHash:     r.worldAssetHash,
		PlayerCount:        len(r.players),
		MaxPlayers:         r.MaxPlayers,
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
		RoomID:             r.ID,
		Name:               r.Name,
		LayoutType:         r.layoutType,
		RoundRadius:        protocol.NormalizeRoundRadius(r.roundRadius),
		WorldType:          r.worldType,
		WorldOwnerPlayerID: r.worldOwnerID,
		MaxPlayers:         r.MaxPlayers,
		Players:            list,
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
