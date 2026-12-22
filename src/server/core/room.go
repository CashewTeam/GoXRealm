package core

import (
	"errors"
	"math"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/protocol"
)

var (
	ErrRoomFull                 = errors.New("room is full")
	ErrRoomNotFound             = errors.New("room not found")
	ErrInvalidPassword          = errors.New("invalid room password")
	ErrSeatOccupied             = errors.New("seat is already occupied")
	ErrInvalidSeat              = errors.New("invalid seat index")
	ErrBuiltInDemoRoomProtected = errors.New("内置演示世界房间不可删除")
	ErrInvalidBrowserURL        = errors.New("invalid browser url: only http:// and https:// are allowed")
	errBrowserSiteDenied        = errors.New("此网站不符合公开房间的浏览器访问设置")
	ErrInvalidBrowserAction     = errors.New("invalid browser control action")
)

// Room manages a set of players sharing state, seat assignments, VMC poses, chat, voice, and an E2E room key.
type Room struct {
	ID         uint32
	Name       string
	MaxPlayers int
	Key        []byte

	mu                     sync.RWMutex
	worldID                string
	worldName              string
	visibility             protocol.RoomVisibility
	inviteCode             string
	creatorUUID            string
	creatorName            string
	creatorFriendSnapshot  map[string]struct{}
	layoutType             protocol.RoomLayoutType
	roundRadius            float32
	worldType              protocol.RoomWorldType
	worldEpoch             uint64
	worldOwnerID           uint32
	worldOwnerName         string
	worldAssetHash         string
	worldAssetSize         int64
	worldAssetPlainSize    int64
	worldAssetName         string
	worldAssetKind         string
	worldAssetScene        string
	worldAssetEncrypted    bool
	worldAssetIV           string
	worldAssetPlainHash    string
	worldAssetPskIV        string
	worldSourcePath        string
	worldGlbHash           string
	worldGlbSize           int64
	worldGlbPlainSize      int64
	worldGlbIV             string
	worldGlbPlainHash      string
	worldGlbPskIV          string
	worldGlbPath           string
	worldRotationDeg       [3]float32
	passwordProtected      bool
	coverHash              string
	coverPath              string
	persistent             bool
	isBuiltInDemo          bool
	worldRevision          uint64
	xrMeshes               map[string]protocol.XRMeshChunkData
	pendingResetRevision   uint64
	pendingResetBatchCount int
	pendingResetReceived   map[int]bool
	pendingResetMeshes     map[string]protocol.XRMeshChunkData
	worldSyncMu            sync.Mutex // serializes XR mesh mutations, snapshots, and outbound batch ordering
	browserPolicy          *browserPolicy
	browserState           protocol.BrowserStateData
	players                map[uint32]*Player
	seats                  map[int]uint32 // 1-based SeatIndex -> PlayerID
}

func newRoom(id uint32, name string, maxPlayers int, layoutType protocol.RoomLayoutType, worldType ...protocol.RoomWorldType) *Room {
	wt := protocol.WorldTypeDefault
	if len(worldType) > 0 {
		wt = protocol.NormalizeRoomWorldType(worldType[0])
	}
	return newRoomWithRadius(id, name, maxPlayers, layoutType, wt, protocol.DefaultRoundRadius, nil)
}

func newRoomWithRadius(id uint32, name string, maxPlayers int, layoutType protocol.RoomLayoutType, worldType protocol.RoomWorldType, roundRadius float32, policy *browserPolicy) *Room {
	key, _ := vrmcrypto.GenerateRandomKey()
	return &Room{
		ID:            id,
		Name:          name,
		MaxPlayers:    maxPlayers,
		Key:           key,
		worldID:       protocol.BuiltInXRWorldID,
		worldName:     protocol.BuiltInXRWorldName,
		visibility:    protocol.RoomVisibilityPublic,
		layoutType:    protocol.NormalizeRoomLayout(layoutType),
		roundRadius:   protocol.NormalizeRoundRadius(roundRadius),
		worldType:     protocol.NormalizeRoomWorldType(worldType),
		xrMeshes:      make(map[string]protocol.XRMeshChunkData),
		browserState:  protocol.BrowserStateData{RoomID: id},
		browserPolicy: policy,
		players:       make(map[uint32]*Player),
		seats:         make(map[int]uint32),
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
	p, ok, _, _ := r.RemovePlayerWithEvents(playerID)
	return p, ok
}

// RemoveAndCheckWorldOwner removes playerID and, if they were the active XR world owner,
// clears the owner fields while preserving the room's worldType and last xrPlanes snapshot.
func (r *Room) RemoveAndCheckWorldOwner(playerID uint32) (*Player, bool, *protocol.RoomWorldUpdatedData) {
	p, ok, worldEv, _ := r.RemovePlayerWithEvents(playerID)
	return p, ok, worldEv
}

// RemovePlayerWithEvents removes playerID, updates XR world owner and shared browser controller state,
// and returns updates to broadcast. Permanent rooms keep playback until the empty timer expires.
func (r *Room) RemovePlayerWithEvents(playerID uint32) (*Player, bool, *protocol.RoomWorldUpdatedData, *protocol.BrowserStateData) {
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
	var browserEv *protocol.BrowserStateData
	if len(r.players) == 0 && r.autoDestroyLocked() {
		nextRev := r.browserState.Revision
		if r.browserState.Active || r.browserState.ControllerPlayerID != 0 {
			nextRev++
		}
		r.browserState = protocol.BrowserStateData{
			RoomID:   r.ID,
			Active:   false,
			Revision: nextRev,
		}
	} else if r.browserState.ControllerPlayerID == playerID {
		nowMs := time.Now().UnixMilli()
		r.projectBrowserPositionLocked(nowMs)
		r.browserState.RoomID = r.ID
		r.browserState.ControllerPlayerID = 0
		r.browserState.ControllerName = ""
		r.browserState.Revision++
		r.browserState.ServerTimeMs = nowMs
		if r.browserState.Active && len(r.players) > 0 {
			ev := r.browserState
			browserEv = &ev
		}
	}
	return p, ok, worldEv, browserEv
}

// BrowserStateSnapshot returns a copy of the room's active browser state, or nil when inactive.
func (r *Room) BrowserStateSnapshot() *protocol.BrowserStateData {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.browserState.Active {
		return nil
	}
	cp := r.browserState
	cp.RoomID = r.ID
	return &cp
}

func (r *Room) autoDestroyLocked() bool {
	return r.ID != protocol.LobbyRoomID && !r.isBuiltInDemo &&
		!(r.worldType == protocol.WorldTypeUSD && r.persistent)
}

// ResetBrowserState clears the room's shared browser state.
func (r *Room) ResetBrowserState() {
	r.mu.Lock()
	r.browserState = protocol.BrowserStateData{
		RoomID:   r.ID,
		Active:   false,
		Revision: r.browserState.Revision + 1,
	}
	r.mu.Unlock()
}

func (r *Room) projectBrowserPositionLocked(nowMs int64) {
	if !r.browserState.Active || r.browserState.IsLive || !r.browserState.Playing {
		return
	}
	if r.browserState.ServerTimeMs <= 0 || nowMs <= r.browserState.ServerTimeMs {
		return
	}
	rate := r.browserState.PlaybackRate
	if rate <= 0 {
		rate = 1.0
	}
	nextPos := r.browserState.PositionSec + (float64(nowMs-r.browserState.ServerTimeMs)/1000.0)*rate
	if r.browserState.DurationSec > 0 && nextPos > r.browserState.DurationSec {
		nextPos = r.browserState.DurationSec
	}
	if nextPos < 0 {
		nextPos = 0
	}
	r.browserState.PositionSec = nextPos
}

func sanitizeBrowserURL(raw string, policy *browserPolicy) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ErrInvalidBrowserURL
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return "", ErrInvalidBrowserURL
		}
	}
	if len(s) > protocol.MaxBrowserURLLen {
		cut := protocol.MaxBrowserURLLen
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	parsed, err := url.Parse(s)
	if err != nil {
		return "", ErrInvalidBrowserURL
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", ErrInvalidBrowserURL
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return "", ErrInvalidBrowserURL
	}
	if policy != nil && !policy.allows(parsed) {
		return "", errBrowserSiteDenied
	}
	return s, nil
}

func sanitizeBrowserTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if runes := []rune(s); len(runes) > protocol.MaxBrowserTitleRunes {
		return string(runes[:protocol.MaxBrowserTitleRunes])
	}
	return s
}

func sanitizeNonNegFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return v
}

func sanitizePlaybackRate(v float64, fallback float64) float64 {
	if !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 && v <= 16 {
		return v
	}
	if !math.IsNaN(fallback) && !math.IsInf(fallback, 0) && fallback > 0 && fallback <= 16 {
		return fallback
	}
	return 1.0
}

func (r *Room) closeBrowserLocked(nowMs int64) protocol.BrowserStateData {
	r.browserState = protocol.BrowserStateData{
		RoomID:       r.ID,
		Active:       false,
		Revision:     r.browserState.Revision + 1,
		ServerTimeMs: nowMs,
	}
	return r.browserState
}

// ApplyBrowserControl applies a member's shared browser control action against the room's authoritative state.
// Returns (nextState, shouldBroadcast, err).
func (r *Room) ApplyBrowserControl(player *Player, req protocol.BrowserControlRequest) (protocol.BrowserStateData, bool, error) {
	if player == nil {
		return protocol.BrowserStateData{}, false, errors.New("player is nil")
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	nowMs := time.Now().UnixMilli()

	r.mu.Lock()
	defer r.mu.Unlock()
	// Ignore controls queued by a previous room while the client was switching.
	if req.RoomID != nil && *req.RoomID != r.ID {
		return r.browserState, false, nil
	}
	if action == protocol.BrowserActionHeartbeat && (r.browserState.ControllerPlayerID == 0 || r.browserState.ControllerPlayerID != player.ID) {
		return r.browserState, false, nil
	}
	policy := r.browserPolicy
	if r.visibility.IsPrivate() {
		policy = nil
	}
	var cleanURL string
	usesURL := action != protocol.BrowserActionClose && action != protocol.BrowserActionReleaseControl
	if action == protocol.BrowserActionNavigate || (usesURL && strings.TrimSpace(req.URL) != "") {
		var err error
		cleanURL, err = sanitizeBrowserURL(req.URL, policy)
		if err != nil {
			return protocol.BrowserStateData{}, false, err
		}
	}
	r.browserState.RoomID = r.ID

	switch action {
	case protocol.BrowserActionTakeControl:
		if cleanURL != "" {
			r.browserState.Active = true
			r.browserState.URL = cleanURL
			if title := sanitizeBrowserTitle(req.Title); title != "" {
				r.browserState.Title = title
			}
			if req.HasVideo || req.IsLive {
				r.browserState.HasVideo = true
				r.browserState.IsLive = req.IsLive
				r.browserState.Playing = req.Playing
				if req.IsLive {
					r.browserState.PositionSec = 0
					r.browserState.DurationSec = 0
					r.browserState.PlaybackRate = 1.0
				} else {
					r.browserState.PositionSec = sanitizeNonNegFloat(req.PositionSec)
					r.browserState.DurationSec = sanitizeNonNegFloat(req.DurationSec)
					r.browserState.PlaybackRate = sanitizePlaybackRate(req.PlaybackRate, 1.0)
				}
			}
		} else {
			r.projectBrowserPositionLocked(nowMs)
		}
		r.browserState.ControllerPlayerID = player.ID
		r.browserState.ControllerName = player.Name
		r.browserState.Revision++
		r.browserState.ServerTimeMs = nowMs
		return r.browserState, true, nil

	case protocol.BrowserActionReleaseControl:
		if r.browserState.ControllerPlayerID != player.ID {
			return r.browserState, false, nil
		}
		r.projectBrowserPositionLocked(nowMs)
		r.browserState.ControllerPlayerID = 0
		r.browserState.ControllerName = ""
		r.browserState.Revision++
		r.browserState.ServerTimeMs = nowMs
		return r.browserState, true, nil

	case protocol.BrowserActionNavigate:
		r.browserState.Active = true
		r.browserState.ControllerPlayerID = player.ID
		r.browserState.ControllerName = player.Name
		r.browserState.URL = cleanURL
		r.browserState.Title = sanitizeBrowserTitle(req.Title)
		r.browserState.HasVideo = req.HasVideo || req.IsLive
		r.browserState.IsLive = req.IsLive
		r.browserState.Playing = req.Playing
		if req.IsLive {
			r.browserState.PositionSec = 0
			r.browserState.DurationSec = 0
			r.browserState.PlaybackRate = 1.0
		} else {
			r.browserState.PositionSec = sanitizeNonNegFloat(req.PositionSec)
			r.browserState.DurationSec = sanitizeNonNegFloat(req.DurationSec)
			r.browserState.PlaybackRate = sanitizePlaybackRate(req.PlaybackRate, 1.0)
		}
		r.browserState.Revision++
		r.browserState.ServerTimeMs = nowMs
		return r.browserState, true, nil

	case protocol.BrowserActionPlay, protocol.BrowserActionPause:
		if cleanURL != "" {
			r.browserState.Active = true
			r.browserState.URL = cleanURL
		}
		if !r.browserState.Active {
			return r.browserState, false, nil
		}
		r.projectBrowserPositionLocked(nowMs)
		r.browserState.ControllerPlayerID = player.ID
		r.browserState.ControllerName = player.Name
		if title := sanitizeBrowserTitle(req.Title); title != "" {
			r.browserState.Title = title
		}
		r.browserState.HasVideo = true
		if req.IsLive {
			r.browserState.IsLive = true
		}
		r.browserState.Playing = action == protocol.BrowserActionPlay
		if r.browserState.IsLive {
			r.browserState.PositionSec = 0
			r.browserState.DurationSec = 0
			r.browserState.PlaybackRate = 1.0
		} else {
			if req.DurationSec > 0 {
				r.browserState.DurationSec = sanitizeNonNegFloat(req.DurationSec)
			}
			if req.PositionSec > 0 || req.HasVideo || req.DurationSec > 0 {
				r.browserState.PositionSec = sanitizeNonNegFloat(req.PositionSec)
			}
			r.browserState.PlaybackRate = sanitizePlaybackRate(req.PlaybackRate, r.browserState.PlaybackRate)
		}
		r.browserState.Revision++
		r.browserState.ServerTimeMs = nowMs
		return r.browserState, true, nil

	case protocol.BrowserActionSeek:
		if req.IsLive || r.browserState.IsLive {
			if r.browserState.IsLive {
				r.browserState.PositionSec = 0
				r.browserState.DurationSec = 0
			}
			return r.browserState, false, nil
		}
		if cleanURL != "" {
			r.browserState.Active = true
			r.browserState.URL = cleanURL
		}
		if !r.browserState.Active {
			return r.browserState, false, nil
		}
		r.browserState.ControllerPlayerID = player.ID
		r.browserState.ControllerName = player.Name
		if title := sanitizeBrowserTitle(req.Title); title != "" {
			r.browserState.Title = title
		}
		r.browserState.HasVideo = true
		r.browserState.IsLive = false
		r.browserState.Playing = req.Playing
		r.browserState.PositionSec = sanitizeNonNegFloat(req.PositionSec)
		if req.DurationSec > 0 {
			r.browserState.DurationSec = sanitizeNonNegFloat(req.DurationSec)
		}
		r.browserState.PlaybackRate = sanitizePlaybackRate(req.PlaybackRate, r.browserState.PlaybackRate)
		r.browserState.Revision++
		r.browserState.ServerTimeMs = nowMs
		return r.browserState, true, nil

	case protocol.BrowserActionHeartbeat:
		if cleanURL != "" {
			r.browserState.Active = true
			r.browserState.URL = cleanURL
		}
		if !r.browserState.Active {
			return r.browserState, false, nil
		}
		r.browserState.ControllerName = player.Name
		if title := sanitizeBrowserTitle(req.Title); title != "" {
			r.browserState.Title = title
		}
		r.browserState.HasVideo = req.HasVideo || req.IsLive
		r.browserState.IsLive = req.IsLive
		r.browserState.Playing = req.Playing
		if req.IsLive {
			r.browserState.PositionSec = 0
			r.browserState.DurationSec = 0
			r.browserState.PlaybackRate = 1.0
		} else {
			r.browserState.PositionSec = sanitizeNonNegFloat(req.PositionSec)
			r.browserState.DurationSec = sanitizeNonNegFloat(req.DurationSec)
			r.browserState.PlaybackRate = sanitizePlaybackRate(req.PlaybackRate, r.browserState.PlaybackRate)
		}
		r.browserState.Revision++
		r.browserState.ServerTimeMs = nowMs
		return r.browserState, true, nil

	case protocol.BrowserActionClose:
		return r.closeBrowserLocked(nowMs), true, nil

	default:
		return protocol.BrowserStateData{}, false, ErrInvalidBrowserAction
	}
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

func (r *Room) WorldID() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.worldID == "" {
		return protocol.BuiltInXRWorldID
	}
	return r.worldID
}

func (r *Room) WorldName() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.worldName == "" && (r.worldID == "" || r.worldID == protocol.BuiltInXRWorldID) {
		return protocol.BuiltInXRWorldName
	}
	return r.worldName
}

func (r *Room) SetWorldRef(worldID, worldName string) {
	r.mu.Lock()
	if strings.TrimSpace(worldID) == "" {
		r.worldID = protocol.BuiltInXRWorldID
		r.worldName = protocol.BuiltInXRWorldName
	} else {
		r.worldID = strings.TrimSpace(worldID)
		r.worldName = strings.TrimSpace(worldName)
	}
	r.mu.Unlock()
}

func (r *Room) Visibility() protocol.RoomVisibility {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return protocol.NormalizeRoomVisibility(r.visibility)
}

func (r *Room) IsPrivate() bool {
	return r.Visibility().IsPrivate()
}

func (r *Room) InviteCode() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.inviteCode
}

// SetVisibility returns a close event when publishing a private room
// would expose a URL that cannot be shared publicly.
func (r *Room) SetVisibility(vis protocol.RoomVisibility, inviteCode string) *protocol.BrowserStateData {
	norm := protocol.NormalizeRoomVisibility(vis)
	r.mu.Lock()
	defer r.mu.Unlock()
	wasPrivate := r.visibility.IsPrivate()
	r.visibility = norm
	if norm.IsPrivate() {
		r.inviteCode = NormalizeInviteCode(inviteCode)
		return nil
	}
	r.inviteCode = ""
	if wasPrivate && r.browserState.Active {
		if _, err := sanitizeBrowserURL(r.browserState.URL, r.browserPolicy); err != nil {
			closed := r.closeBrowserLocked(time.Now().UnixMilli())
			return &closed
		}
	}
	return nil
}

func (r *Room) CreatorUUID() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.creatorUUID
}

func (r *Room) CreatorName() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.creatorName
}

func (r *Room) SetCreator(uuid, name string, friendSnapshot map[string]struct{}) {
	r.mu.Lock()
	r.creatorUUID = protocol.NormalizeUUID(uuid)
	r.creatorName = strings.TrimSpace(name)
	if len(friendSnapshot) > 0 {
		copied := make(map[string]struct{}, len(friendSnapshot))
		for k := range friendSnapshot {
			copied[k] = struct{}{}
		}
		r.creatorFriendSnapshot = copied
	} else {
		r.creatorFriendSnapshot = nil
	}
	r.mu.Unlock()
}

func (r *Room) CreatorHadFriend(uuid string) bool {
	norm := protocol.NormalizeUUID(uuid)
	if norm == "" {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.creatorFriendSnapshot == nil {
		return false
	}
	_, ok := r.creatorFriendSnapshot[norm]
	return ok
}

func (r *Room) UpdateCreatorFriendSnapshot(friendSnapshot map[string]struct{}) {
	r.mu.Lock()
	if len(friendSnapshot) > 0 {
		copied := make(map[string]struct{}, len(friendSnapshot))
		for k := range friendSnapshot {
			copied[k] = struct{}{}
		}
		r.creatorFriendSnapshot = copied
	} else {
		r.creatorFriendSnapshot = nil
	}
	r.mu.Unlock()
}

func (r *Room) HasPlayer(playerID uint32) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.players[playerID]
	return ok
}

func (r *Room) HasPlayerUUID(uuid string) bool {
	norm := protocol.NormalizeUUID(uuid)
	if norm == "" {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.players {
		if p != nil && p.UUID == norm {
			return true
		}
	}
	return false
}

func (r *Room) Members() []*Player {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Player, 0, len(r.players))
	for _, p := range r.players {
		if p != nil {
			out = append(out, p)
		}
	}
	return out
}

func (r *Room) WorldOwnerID() uint32 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.worldOwnerID
}

func (r *Room) IsPersistent() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.persistent
}

func (r *Room) SetPersistent(v bool) {
	r.mu.Lock()
	r.persistent = v
	r.mu.Unlock()
}

func (r *Room) IsBuiltInDemo() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.isBuiltInDemo
}

func (r *Room) SetBuiltInDemo(v bool) {
	r.mu.Lock()
	r.isBuiltInDemo = v
	r.mu.Unlock()
}

func (r *Room) SetCover(coverHash, coverPath string) {
	r.mu.Lock()
	r.coverHash = strings.ToLower(strings.TrimSpace(coverHash))
	r.coverPath = strings.TrimSpace(coverPath)
	r.mu.Unlock()
}

func (r *Room) SetWorldRotationDeg(rot [3]float32) {
	r.mu.Lock()
	r.worldRotationDeg = NormalizeWorldRotationDeg(rot)
	r.mu.Unlock()
}

func (r *Room) WorldRotationDeg() [3]float32 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.worldRotationDeg
}

func (r *Room) UpdateSettings(name string, maxPlayers int, layoutType protocol.RoomLayoutType, roundRadius float32) []protocol.PlayerSeatAssignment {
	r.mu.Lock()
	defer r.mu.Unlock()
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		r.Name = trimmed
	}
	if maxPlayers > 0 {
		r.MaxPlayers = maxPlayers
	}
	r.layoutType = protocol.NormalizeRoomLayout(layoutType)
	if roundRadius > 0 {
		r.roundRadius = protocol.NormalizeRoundRadius(roundRadius)
	}
	return r.recomputeSeatsLocked()
}

func sealWorldAssetKeys(roomKey []byte, meta WorldAssetMeta, roomPassword string) (iv string, pskIV string, err error) {
	plainSum, err := meta.PlainHashBytes()
	if err != nil {
		return "", "", err
	}
	iv, err = vrmcrypto.SealConvergentChunkedPlainHash(roomKey, plainSum)
	if err != nil {
		return "", "", err
	}
	if roomPassword != "" {
		pskIV, err = vrmcrypto.SealConvergentPskPlainHash(roomPassword, plainSum)
		if err != nil {
			return "", "", err
		}
	}
	return iv, pskIV, nil
}

// SetUSDWorldAsset configures the room as WorldTypeUSD backed by an indexed convergent-encrypted USDZ blob.
func (r *Room) SetUSDWorldAsset(meta WorldAssetMeta, usdzPath string, roomPassword string) (protocol.RoomWorldUpdatedData, error) {
	iv, pskIV, err := sealWorldAssetKeys(r.Key, meta, roomPassword)
	if err != nil {
		return protocol.RoomWorldUpdatedData{}, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.worldType = protocol.WorldTypeUSD
	r.worldEpoch++
	r.worldOwnerID = 0
	r.worldOwnerName = ""
	r.worldRevision = 0
	r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
	r.clearPendingResetLocked()
	r.worldAssetHash = meta.BlobHash
	r.worldAssetSize = meta.CipherSize
	r.worldAssetPlainSize = meta.PlainSize
	r.worldAssetName = meta.FileName
	r.worldAssetKind = meta.AssetKind
	r.worldAssetScene = meta.BundleScene
	r.worldAssetEncrypted = true
	r.worldAssetIV = iv
	r.worldAssetPlainHash = meta.PlainHash
	r.worldAssetPskIV = pskIV
	r.worldSourcePath = strings.TrimSpace(usdzPath)
	r.passwordProtected = roomPassword != ""
	return r.worldStateEventLocked(nil), nil
}

// SetUSDWorldGLB attaches a companion .glb blob to an existing USD world room.
func (r *Room) SetUSDWorldGLB(meta WorldAssetMeta, glbPath string, roomPassword string) (protocol.RoomWorldUpdatedData, error) {
	iv, pskIV, err := sealWorldAssetKeys(r.Key, meta, roomPassword)
	if err != nil {
		return protocol.RoomWorldUpdatedData{}, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.worldGlbHash = meta.BlobHash
	r.worldGlbSize = meta.CipherSize
	r.worldGlbPlainSize = meta.PlainSize
	r.worldGlbIV = iv
	r.worldGlbPlainHash = meta.PlainHash
	r.worldGlbPskIV = pskIV
	r.worldGlbPath = strings.TrimSpace(glbPath)
	return r.worldStateEventLocked(nil), nil
}

// ClearUSDWorldGLB removes any companion .glb association from the room.
func (r *Room) ClearUSDWorldGLB() protocol.RoomWorldUpdatedData {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearWorldGLBLocked()
	return r.worldStateEventLocked(nil)
}

func (r *Room) clearWorldGLBLocked() {
	r.worldGlbHash = ""
	r.worldGlbSize = 0
	r.worldGlbPlainSize = 0
	r.worldGlbIV = ""
	r.worldGlbPlainHash = ""
	r.worldGlbPskIV = ""
	r.worldGlbPath = ""
}

func (r *Room) clearWorldAssetLocked() {
	r.worldAssetHash = ""
	r.worldAssetSize = 0
	r.worldAssetPlainSize = 0
	r.worldAssetName = ""
	r.worldAssetKind = ""
	r.worldAssetScene = ""
	r.worldAssetEncrypted = false
	r.worldAssetIV = ""
	r.worldAssetPlainHash = ""
	r.worldAssetPskIV = ""
	r.worldSourcePath = ""
	r.clearWorldGLBLocked()
	r.worldRotationDeg = [3]float32{}
}

func (r *Room) PersistentConfig() PersistentRoomConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var rot [3]float32
	if r.worldType == protocol.WorldTypeUSD {
		rot = NormalizeWorldRotationDeg(r.worldRotationDeg)
	}
	return PersistentRoomConfig{
		RoomID:           r.ID,
		WorldID:          r.worldID,
		Name:             r.Name,
		Visibility:       protocol.NormalizeRoomVisibility(r.visibility),
		InviteCode:       r.inviteCode,
		CreatorUUID:      r.creatorUUID,
		CreatorName:      r.creatorName,
		MaxPlayers:       r.MaxPlayers,
		LayoutType:       r.layoutType,
		RoundRadius:      protocol.NormalizeRoundRadius(r.roundRadius),
		WorldType:        r.worldType,
		USDZPath:         r.worldSourcePath,
		GLBPath:          r.worldGlbPath,
		CoverPath:        r.coverPath,
		CoverHash:        r.coverHash,
		WorldAssetHash:   r.worldAssetHash,
		WorldGlbHash:     r.worldGlbHash,
		WorldRotationDeg: rot,
		IsBuiltInDemo:    r.isBuiltInDemo,
	}
}

func (r *Room) WorldStateEvent(seats []protocol.PlayerSeatAssignment) protocol.RoomWorldUpdatedData {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.worldStateEventLocked(seats)
}

func (r *Room) worldStateEventLocked(seats []protocol.PlayerSeatAssignment) protocol.RoomWorldUpdatedData {
	ev := protocol.RoomWorldUpdatedData{
		RoomID:              r.ID,
		WorldType:           r.worldType,
		WorldEpoch:          r.worldEpoch,
		WorldOwnerPlayerID:  r.worldOwnerID,
		WorldOwnerName:      r.worldOwnerName,
		WorldAssetHash:      r.worldAssetHash,
		WorldAssetSize:      r.worldAssetSize,
		WorldAssetPlainSize: r.worldAssetPlainSize,
		WorldAssetName:      r.worldAssetName,
		WorldAssetKind:      r.worldAssetKind,
		WorldAssetScene:     r.worldAssetScene,
		WorldAssetEncrypted: r.worldAssetEncrypted,
		WorldAssetIV:        r.worldAssetIV,
		WorldGlbHash:        r.worldGlbHash,
		WorldGlbSize:        r.worldGlbSize,
		WorldGlbIV:          r.worldGlbIV,
		Seats:               seats,
	}
	if r.worldType == protocol.WorldTypeUSD {
		rot := NormalizeWorldRotationDeg(r.worldRotationDeg)
		ev.WorldRotationDeg = &rot
	}
	if r.worldAssetHash != "" {
		ev.WorldAssetURL = "/api/v1/worlds/" + r.worldAssetHash
		if r.passwordProtected {
			ev.WorldAssetPskIV = r.worldAssetPskIV
		} else {
			ev.WorldAssetPlainHash = r.worldAssetPlainHash
		}
	}
	return ev
}

func (r *Room) clearPendingResetLocked() {
	r.pendingResetRevision = 0
	r.pendingResetBatchCount = 0
	r.pendingResetReceived = nil
	r.pendingResetMeshes = nil
}

func (r *Room) SetWorldType(wt protocol.RoomWorldType, assetHash string) protocol.RoomWorldUpdatedData {
	r.mu.Lock()
	defer r.mu.Unlock()
	normalized := protocol.NormalizeRoomWorldType(wt)
	r.worldType = normalized
	r.worldEpoch++
	r.worldOwnerID = 0
	r.worldOwnerName = ""
	r.worldRevision = 0
	r.clearPendingResetLocked()
	if normalized == protocol.WorldTypeUSD {
		r.worldAssetHash = strings.TrimSpace(assetHash)
	} else {
		r.clearWorldAssetLocked()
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
	r.worldEpoch++
	r.worldOwnerID = p.ID
	r.worldOwnerName = p.Name
	r.clearWorldAssetLocked()
	r.worldRevision = 0
	r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
	r.clearPendingResetLocked()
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
	r.clearPendingResetLocked()
	return r.worldStateEventLocked(nil), true
}

func (r *Room) ResetWorldState() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.worldType = protocol.WorldTypeDefault
	r.worldEpoch++
	r.worldOwnerID = 0
	r.worldOwnerName = ""
	r.clearWorldAssetLocked()
	r.worldRevision = 0
	r.xrMeshes = make(map[string]protocol.XRMeshChunkData)
	r.clearPendingResetLocked()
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
	DroppedInvalid        int
	DroppedCapacity       int
	CachedCount           int
	BroadcastFullSnapshot bool
}

func (r *Room) ApplyXRWorldSync(ownerID uint32, sync protocol.XRWorldSyncData) (protocol.XRWorldSyncData, bool) {
	out, accepted, _ := r.ApplyXRWorldSyncWithStats(ownerID, sync)
	return out, accepted
}

func sanitizeIntoMeshMap(upserts []protocol.XRMeshChunkData, target map[string]protocol.XRMeshChunkData, stats *XRWorldSyncApplyStats) []protocol.XRMeshChunkData {
	if len(upserts) == 0 {
		return nil
	}
	cleaned := make([]protocol.XRMeshChunkData, 0, len(upserts))
	for _, raw := range upserts {
		chunk, ok := protocol.SanitizeXRMeshChunk(raw)
		if !ok {
			stats.DroppedInvalid++
			continue
		}
		if _, exists := target[chunk.ID]; !exists && len(target) >= protocol.MaxXRMeshChunksPerRoom {
			stats.DroppedCapacity++
			continue
		}
		target[chunk.ID] = chunk
		cleaned = append(cleaned, chunk)
	}
	return cleaned
}

func (r *Room) ApplyXRWorldSyncWithStats(ownerID uint32, sync protocol.XRWorldSyncData) (protocol.XRWorldSyncData, bool, XRWorldSyncApplyStats) {
	var stats XRWorldSyncApplyStats
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.worldType != protocol.WorldTypeXR || r.worldOwnerID == 0 || r.worldOwnerID != ownerID {
		return protocol.XRWorldSyncData{}, false, stats
	}

	// Stage multi-batch reset uploads off to the side until every batch arrives so subscribers
	// never observe a partial snapshot mid-upload.
	if sync.BatchCount > 1 {
		if sync.Reset && sync.BatchIndex == 0 {
			if sync.Revision > 0 && sync.Revision < r.worldRevision {
				return protocol.XRWorldSyncData{}, false, stats
			}
			rev := sync.Revision
			if rev == 0 {
				rev = r.worldRevision + 1
			}
			r.pendingResetRevision = rev
			r.pendingResetBatchCount = sync.BatchCount
			r.pendingResetReceived = make(map[int]bool, sync.BatchCount)
			r.pendingResetMeshes = make(map[string]protocol.XRMeshChunkData, len(sync.MeshUpserts))
			cleanTrimmedIDs(sync.MeshRemoved, r.pendingResetMeshes)
			sanitizeIntoMeshMap(sync.MeshUpserts, r.pendingResetMeshes, &stats)
			r.pendingResetReceived[0] = true
			stats.CachedCount = len(r.xrMeshes)
			return protocol.XRWorldSyncData{}, true, stats
		}
		if r.pendingResetBatchCount > 1 &&
			sync.BatchIndex >= 0 &&
			sync.BatchIndex < r.pendingResetBatchCount &&
			(sync.Revision == 0 || sync.Revision == r.pendingResetRevision) {
			cleanTrimmedIDs(sync.MeshRemoved, r.pendingResetMeshes)
			sanitizeIntoMeshMap(sync.MeshUpserts, r.pendingResetMeshes, &stats)
			r.pendingResetReceived[sync.BatchIndex] = true
			if len(r.pendingResetReceived) < r.pendingResetBatchCount {
				stats.CachedCount = len(r.xrMeshes)
				return protocol.XRWorldSyncData{}, true, stats
			}
			r.xrMeshes = r.pendingResetMeshes
			r.worldRevision = r.pendingResetRevision
			r.clearPendingResetLocked()
			stats.CachedCount = len(r.xrMeshes)
			stats.BroadcastFullSnapshot = true
			return protocol.XRWorldSyncData{
				RoomID:      r.ID,
				Revision:    r.worldRevision,
				WorldEpoch:  r.worldEpoch,
				Reset:       true,
				TotalChunks: len(r.xrMeshes),
			}, true, stats
		}
	}

	if sync.Revision > 0 && sync.Revision < r.worldRevision {
		return protocol.XRWorldSyncData{}, false, stats
	}
	r.clearPendingResetLocked()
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
	cleanedUpserts := sanitizeIntoMeshMap(sync.MeshUpserts, r.xrMeshes, &stats)
	stats.CachedCount = len(r.xrMeshes)
	return protocol.XRWorldSyncData{
		RoomID:      r.ID,
		Revision:    sync.Revision,
		WorldEpoch:  r.worldEpoch,
		Reset:       sync.Reset,
		BatchIndex:  0,
		BatchCount:  1,
		TotalChunks: len(r.xrMeshes),
		MeshUpserts: cleanedUpserts,
		MeshRemoved: cleanedRemoved,
	}, true, stats
}

func (r *Room) SnapshotXRWorld() (protocol.RoomWorldType, uint64, []protocol.XRMeshChunkData) {
	wt, rev, _, meshes := r.SnapshotXRWorldWithEpoch()
	return wt, rev, meshes
}

func (r *Room) SnapshotXRWorldWithEpoch() (protocol.RoomWorldType, uint64, uint64, []protocol.XRMeshChunkData) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	meshes := make([]protocol.XRMeshChunkData, 0, len(r.xrMeshes))
	for _, m := range r.xrMeshes {
		meshes = append(meshes, m)
	}
	return r.worldType, r.worldRevision, r.worldEpoch, meshes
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
	return r.info(false, false, nil)
}

func (r *Room) InfoForMember() protocol.RoomInfo {
	return r.info(true, true, nil)
}

func (r *Room) InfoForViewer(includeInviteCode bool, friendHintNames []string) protocol.RoomInfo {
	return r.info(false, includeInviteCode, friendHintNames)
}

func (r *Room) info(includeRoomKeyIV bool, includeInviteCode bool, friendHintNames []string) protocol.RoomInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	vis := protocol.NormalizeRoomVisibility(r.visibility)
	wid := r.worldID
	wname := r.worldName
	if wid == "" {
		wid = protocol.BuiltInXRWorldID
		if wname == "" {
			wname = protocol.BuiltInXRWorldName
		}
	}
	info := protocol.RoomInfo{
		RoomID:              r.ID,
		WorldID:             wid,
		WorldName:           wname,
		Name:                r.Name,
		Visibility:          vis,
		CreatorUUID:         r.creatorUUID,
		CreatorName:         r.creatorName,
		LayoutType:          r.layoutType,
		RoundRadius:         protocol.NormalizeRoundRadius(r.roundRadius),
		WorldType:           r.worldType,
		WorldOwnerPlayerID:  r.worldOwnerID,
		WorldOwnerName:      r.worldOwnerName,
		WorldAssetHash:      r.worldAssetHash,
		WorldAssetSize:      r.worldAssetSize,
		WorldAssetPlainSize: r.worldAssetPlainSize,
		WorldAssetName:      r.worldAssetName,
		WorldAssetKind:      r.worldAssetKind,
		WorldAssetScene:     r.worldAssetScene,
		WorldAssetEncrypted: r.worldAssetEncrypted,
		CoverHash:           r.coverHash,
		Persistent:          r.persistent,
		IsBuiltInDemo:       r.isBuiltInDemo,
		PlayerCount:         len(r.players),
		MaxPlayers:          r.MaxPlayers,
	}
	if includeInviteCode && vis.IsPrivate() {
		info.InviteCode = r.inviteCode
	}
	if len(friendHintNames) > 0 {
		info.FriendHintNames = append([]string(nil), friendHintNames...)
	}
	if r.worldType == protocol.WorldTypeUSD {
		rot := NormalizeWorldRotationDeg(r.worldRotationDeg)
		info.WorldRotationDeg = &rot
	}
	if r.worldAssetHash != "" {
		info.WorldAssetURL = "/api/v1/worlds/" + r.worldAssetHash
		if includeRoomKeyIV {
			info.WorldAssetIV = r.worldAssetIV
		}
		if r.passwordProtected {
			info.WorldAssetPskIV = r.worldAssetPskIV
		} else {
			info.WorldAssetPlainHash = r.worldAssetPlainHash
		}
	}
	if r.worldGlbHash != "" {
		info.WorldGlbHash = r.worldGlbHash
		info.WorldGlbSize = r.worldGlbSize
		if includeRoomKeyIV {
			info.WorldGlbIV = r.worldGlbIV
		}
	}
	if r.coverHash != "" {
		info.CoverURL = "/api/v1/covers/" + r.coverHash
	}
	return info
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
	var coverURL string
	if r.coverHash != "" {
		coverURL = "/api/v1/covers/" + r.coverHash
	}
	wid := r.worldID
	wname := r.worldName
	if wid == "" {
		wid = protocol.BuiltInXRWorldID
		if wname == "" {
			wname = protocol.BuiltInXRWorldName
		}
	}
	return RoomSnapshot{
		RoomID:              r.ID,
		WorldID:             wid,
		WorldName:           wname,
		Name:                r.Name,
		Visibility:          protocol.NormalizeRoomVisibility(r.visibility),
		InviteCode:          r.inviteCode,
		CreatorUUID:         r.creatorUUID,
		CreatorName:         r.creatorName,
		LayoutType:          r.layoutType,
		RoundRadius:         protocol.NormalizeRoundRadius(r.roundRadius),
		WorldType:           r.worldType,
		WorldOwnerPlayerID:  r.worldOwnerID,
		WorldAssetHash:      r.worldAssetHash,
		WorldAssetName:      r.worldAssetName,
		WorldAssetKind:      r.worldAssetKind,
		WorldAssetScene:     r.worldAssetScene,
		WorldAssetSize:      r.worldAssetSize,
		WorldAssetPlainSize: r.worldAssetPlainSize,
		WorldGlbHash:        r.worldGlbHash,
		WorldGlbSize:        r.worldGlbSize,
		WorldRotationDeg:    NormalizeWorldRotationDeg(r.worldRotationDeg),
		USDZPath:            r.worldSourcePath,
		GLBPath:             r.worldGlbPath,
		CoverHash:           r.coverHash,
		CoverPath:           r.coverPath,
		CoverURL:            coverURL,
		Persistent:          r.persistent,
		IsBuiltInDemo:       r.isBuiltInDemo,
		MaxPlayers:          r.MaxPlayers,
		Players:             list,
	}
}

func (r *Room) Targets(excludeID uint32) []*Player {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.targetsLocked(excludeID)
}

// Snapshot recipients and revision together so a queued private navigation
// cannot reach players who joined after the room became public.
func (r *Room) browserTargets(revision uint64) []*Player {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if revision != r.browserState.Revision {
		return nil
	}
	return r.targetsLocked(0)
}

func (r *Room) targetsLocked(excludeID uint32) []*Player {
	targets := make([]*Player, 0, len(r.players))
	for id, p := range r.players {
		if id == excludeID {
			continue
		}
		targets = append(targets, p)
	}
	return targets
}
