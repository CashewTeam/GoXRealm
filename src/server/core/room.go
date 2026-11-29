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
	worldType      protocol.RoomWorldType
	xrMode         protocol.XRWorldMode
	worldOwnerID   uint32
	worldOwnerName string
	worldAssetHash string
	worldRevision  uint64
	xrPlanes       map[string]protocol.XRPlaneData
	xrMeshes       map[string]protocol.XRMeshChunkData
	players        map[uint32]*Player
	seats          map[int]uint32 // 1-based SeatIndex -> PlayerID
}

func newRoom(id uint32, name string, maxPlayers int, layoutType protocol.RoomLayoutType, worldType ...protocol.RoomWorldType) *Room {
	key, _ := vrmcrypto.GenerateRandomKey()
	wt := protocol.WorldTypeDefault
	if len(worldType) > 0 {
		wt = protocol.NormalizeRoomWorldType(worldType[0])
	}
	return &Room{
		ID:         id,
		Name:       name,
		MaxPlayers: maxPlayers,
		Key:        key,
		layoutType: protocol.NormalizeRoomLayout(layoutType),
		worldType:  wt,
		xrMode:     protocol.XRModePlane,
		xrPlanes:   make(map[string]protocol.XRPlaneData),
		xrMeshes:   make(map[string]protocol.XRMeshChunkData),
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

	tf := protocol.ComputeSeatTransform(r.layoutType, targetSeat)
	p.SetSeat(targetSeat, tf)
	return tf, nil
}

// SetLayout changes the room seating layout and recomputes authoritative seat Transforms for all members.
func (r *Room) SetLayout(layoutType protocol.RoomLayoutType) []protocol.PlayerSeatAssignment {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.layoutType = protocol.NormalizeRoomLayout(layoutType)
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
	xrMode := r.xrMode
	if xrMode == "" {
		xrMode = protocol.XRModePlane
	}
	return protocol.RoomWorldUpdatedData{
		RoomID:             r.ID,
		WorldType:          r.worldType,
		XRMode:             xrMode,
		WorldOwnerPlayerID: r.worldOwnerID,
		WorldOwnerName:     r.worldOwnerName,
		WorldAssetHash:     r.worldAssetHash,
		Seats:              seats,
	}
}

func (r *Room) SetWorldType(wt protocol.RoomWorldType, assetHash string, xrMode ...protocol.XRWorldMode) protocol.RoomWorldUpdatedData {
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
		r.xrMode = protocol.XRModePlane
		r.xrPlanes = make(map[string]protocol.XRPlaneData)
		r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
	} else if len(xrMode) > 0 && strings.TrimSpace(string(xrMode[0])) != "" {
		nextMode := protocol.NormalizeXRWorldMode(xrMode[0])
		if nextMode != r.xrMode {
			r.xrPlanes = make(map[string]protocol.XRPlaneData)
			r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
		}
		r.xrMode = nextMode
	}
	return r.worldStateEventLocked(nil)
}

func (r *Room) TakeoverXRWorld(p *Player, xrMode ...protocol.XRWorldMode) protocol.RoomWorldUpdatedData {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.worldType = protocol.WorldTypeXR
	r.worldOwnerID = p.ID
	r.worldOwnerName = p.Name
	r.worldAssetHash = ""
	r.worldRevision = 0
	if len(xrMode) > 0 && strings.TrimSpace(string(xrMode[0])) != "" {
		nextMode := protocol.NormalizeXRWorldMode(xrMode[0])
		if nextMode != r.xrMode {
			r.xrPlanes = make(map[string]protocol.XRPlaneData)
			r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
		}
		r.xrMode = nextMode
	} else if r.xrMode == "" {
		r.xrMode = protocol.XRModePlane
	}
	return r.worldStateEventLocked(nil)
}

func (r *Room) SetXRMode(mode protocol.XRWorldMode) protocol.RoomWorldUpdatedData {
	r.mu.Lock()
	defer r.mu.Unlock()
	normalized := protocol.NormalizeXRWorldMode(mode)
	if r.xrMode != normalized {
		r.xrMode = normalized
		r.worldRevision = 0
		r.xrPlanes = make(map[string]protocol.XRPlaneData)
		r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
	}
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
	r.xrMode = protocol.XRModePlane
	r.worldOwnerID = 0
	r.worldOwnerName = ""
	r.worldAssetHash = ""
	r.worldRevision = 0
	r.xrPlanes = make(map[string]protocol.XRPlaneData)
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

func (r *Room) ApplyXRWorldSync(ownerID uint32, sync protocol.XRWorldSyncData) (protocol.XRWorldSyncData, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.worldType != protocol.WorldTypeXR || r.worldOwnerID == 0 || r.worldOwnerID != ownerID {
		return protocol.XRWorldSyncData{}, false
	}
	if sync.Revision > 0 && sync.Revision < r.worldRevision {
		return protocol.XRWorldSyncData{}, false
	}
	if sync.Revision > 0 {
		r.worldRevision = sync.Revision
	} else {
		r.worldRevision++
		sync.Revision = r.worldRevision
	}

	var mode protocol.XRWorldMode
	switch {
	case strings.TrimSpace(string(sync.XRMode)) != "":
		mode = protocol.NormalizeXRWorldMode(sync.XRMode)
	case len(sync.MeshUpserts) > 0 || len(sync.MeshRemoved) > 0:
		mode = protocol.XRModeMesh
	default:
		mode = protocol.XRModePlane
	}

	if mode == protocol.XRModeMesh {
		if sync.Reset || r.xrMode != protocol.XRModeMesh {
			r.xrMeshes = make(map[string]protocol.XRMeshChunkData, len(sync.MeshUpserts))
			r.xrPlanes = make(map[string]protocol.XRPlaneData)
			r.xrMode = protocol.XRModeMesh
		}
		cleanedRemoved := cleanTrimmedIDs(sync.MeshRemoved, r.xrMeshes)
		var cleanedUpserts []protocol.XRMeshChunkData
		if len(sync.MeshUpserts) > 0 {
			cleanedUpserts = make([]protocol.XRMeshChunkData, 0, len(sync.MeshUpserts))
			for _, raw := range sync.MeshUpserts {
				chunk, ok := protocol.SanitizeXRMeshChunk(raw)
				if !ok {
					continue
				}
				if _, exists := r.xrMeshes[chunk.ID]; !exists && len(r.xrMeshes) >= protocol.MaxXRMeshChunksPerRoom {
					continue
				}
				r.xrMeshes[chunk.ID] = chunk
				cleanedUpserts = append(cleanedUpserts, chunk)
			}
		}
		return protocol.XRWorldSyncData{
			RoomID:      r.ID,
			Revision:    sync.Revision,
			XRMode:      protocol.XRModeMesh,
			Reset:       sync.Reset,
			MeshUpserts: cleanedUpserts,
			MeshRemoved: cleanedRemoved,
		}, true
	}

	if sync.Reset || r.xrMode != protocol.XRModePlane {
		r.xrPlanes = make(map[string]protocol.XRPlaneData, len(sync.Upserts))
		r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
		r.xrMode = protocol.XRModePlane
	}
	cleanedRemoved := cleanTrimmedIDs(sync.Removed, r.xrPlanes)
	var cleanedUpserts []protocol.XRPlaneData
	if len(sync.Upserts) > 0 {
		cleanedUpserts = make([]protocol.XRPlaneData, 0, len(sync.Upserts))
		for _, raw := range sync.Upserts {
			plane, ok := protocol.SanitizeXRPlane(raw)
			if !ok {
				continue
			}
			if _, exists := r.xrPlanes[plane.ID]; !exists && len(r.xrPlanes) >= protocol.MaxXRPlanesPerRoom {
				continue
			}
			r.xrPlanes[plane.ID] = plane
			cleanedUpserts = append(cleanedUpserts, plane)
		}
	}

	return protocol.XRWorldSyncData{
		RoomID:   r.ID,
		Revision: sync.Revision,
		XRMode:   protocol.XRModePlane,
		Reset:    sync.Reset,
		Upserts:  cleanedUpserts,
		Removed:  cleanedRemoved,
	}, true
}

func (r *Room) SnapshotXRWorld() (protocol.RoomWorldType, protocol.XRWorldMode, uint64, []protocol.XRPlaneData, []protocol.XRMeshChunkData) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	xrMode := r.xrMode
	if xrMode == "" {
		xrMode = protocol.XRModePlane
	}
	planes := make([]protocol.XRPlaneData, 0, len(r.xrPlanes))
	for _, p := range r.xrPlanes {
		planes = append(planes, p)
	}
	meshes := make([]protocol.XRMeshChunkData, 0, len(r.xrMeshes))
	for _, m := range r.xrMeshes {
		meshes = append(meshes, m)
	}
	return r.worldType, xrMode, r.worldRevision, planes, meshes
}

func (r *Room) SnapshotXRPlanes() (protocol.RoomWorldType, uint64, []protocol.XRPlaneData) {
	wt, _, rev, planes, _ := r.SnapshotXRWorld()
	return wt, rev, planes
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
	xrMode := r.xrMode
	if xrMode == "" {
		xrMode = protocol.XRModePlane
	}
	return protocol.RoomInfo{
		RoomID:             r.ID,
		Name:               r.Name,
		LayoutType:         r.layoutType,
		WorldType:          r.worldType,
		XRMode:             xrMode,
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
