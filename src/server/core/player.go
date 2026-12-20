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
	compactMedia bool
	ID           uint32
	UUID         string
	Name         string
	ClientType   protocol.ClientType
	JoinedAt     time.Time

	mu              sync.RWMutex
	roomID          uint32
	inRoom          bool
	isAdmin         bool
	worldAdmin      bool
	worldSubscribed bool
	seatIndex       int
	avatarHash      string
	avatarEncrypted bool
	avatarIV        string
	transform       protocol.Transform
	lastActiveAt    time.Time
	sessionKey      []byte
	sessionToken    string
	watchedUUIDs    map[string]struct{}
	friendUUIDs     map[string]struct{}
	inviteFailTimes []time.Time
	adminFailTimes  []time.Time

	sender Sender
}

func newPlayer(id uint32, uuid string, hello protocol.HelloData, roomID uint32, sessionKey []byte, sender Sender) *Player {
	now := time.Now()
	name := hello.Name
	if name == "" {
		name = "Player"
	}
	tok, _ := GenerateSessionToken()
	p := &Player{
		compactMedia:    hello.CompactMedia,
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
		sessionToken:    tok,
		sender:          sender,
	}
	if len(hello.FriendUUIDs) > 0 {
		p.SetFriendUUIDs(hello.FriendUUIDs)
	}
	return p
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

func (p *Player) InRoom() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.inRoom
}

func (p *Player) SetInRoom(inRoom bool) {
	p.mu.Lock()
	p.inRoom = inRoom
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
}

func (p *Player) SetWatchedUUIDs(uuids []string) []string {
	cleaned := make([]string, 0, len(uuids))
	watched := make(map[string]struct{}, len(uuids))
	for _, raw := range uuids {
		norm := protocol.NormalizeUUID(raw)
		if norm == "" {
			continue
		}
		if _, dup := watched[norm]; dup {
			continue
		}
		watched[norm] = struct{}{}
		cleaned = append(cleaned, norm)
		if len(cleaned) >= protocol.MaxPresenceQueryUUIDs {
			break
		}
	}
	p.mu.Lock()
	p.watchedUUIDs = watched
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
	return cleaned
}

func (p *Player) WatchesUUID(uuid string) bool {
	norm := protocol.NormalizeUUID(uuid)
	if norm == "" {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.watchedUUIDs == nil {
		return false
	}
	_, ok := p.watchedUUIDs[norm]
	return ok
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

func (p *Player) IsWorldAdmin() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.worldAdmin
}

func (p *Player) SetWorldAdmin(worldAdmin bool) {
	p.mu.Lock()
	p.worldAdmin = worldAdmin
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

func (p *Player) SessionToken() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.sessionToken
}

func (p *Player) SetFriendUUIDs(uuids []string) []string {
	cleaned := make([]string, 0, len(uuids))
	friends := make(map[string]struct{}, len(uuids))
	for _, raw := range uuids {
		norm := protocol.NormalizeUUID(raw)
		if norm == "" || norm == p.UUID {
			continue
		}
		if _, dup := friends[norm]; dup {
			continue
		}
		friends[norm] = struct{}{}
		cleaned = append(cleaned, norm)
	}
	p.mu.Lock()
	p.friendUUIDs = friends
	p.lastActiveAt = time.Now()
	p.mu.Unlock()
	return cleaned
}

func (p *Player) HasFriend(uuid string) bool {
	norm := protocol.NormalizeUUID(uuid)
	if norm == "" {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.friendUUIDs == nil {
		return false
	}
	_, ok := p.friendUUIDs[norm]
	return ok
}

func (p *Player) FriendUUIDSnapshot() map[string]struct{} {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[string]struct{}, len(p.friendUUIDs))
	for u := range p.friendUUIDs {
		out[u] = struct{}{}
	}
	return out
}

// AllowInviteCodeAttempt checks whether the player has exceeded the per-minute failed invite code rate limit.
func (p *Player) AllowInviteCodeAttempt(now time.Time) bool {
	cutoff := now.Add(-time.Minute)
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := p.inviteFailTimes[:0]
	for _, t := range p.inviteFailTimes {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	p.inviteFailTimes = kept
	return len(p.inviteFailTimes) < MaxInviteCodeFailsPerMin
}

// RecordInviteCodeFailure records a failed invite code lookup for sliding-window rate limiting.
func (p *Player) RecordInviteCodeFailure(now time.Time) {
	cutoff := now.Add(-time.Minute)
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := p.inviteFailTimes[:0]
	for _, t := range p.inviteFailTimes {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	p.inviteFailTimes = append(kept, now)
}

const MaxAdminAuthFailsPerMin = 10

// AllowAdminAuthAttempt checks whether the player has exceeded the per-minute failed admin password rate limit.
func (p *Player) AllowAdminAuthAttempt(now time.Time) bool {
	cutoff := now.Add(-time.Minute)
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := p.adminFailTimes[:0]
	for _, t := range p.adminFailTimes {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	p.adminFailTimes = kept
	return len(p.adminFailTimes) < MaxAdminAuthFailsPerMin
}

// RecordAdminAuthFailure records a failed admin password verification for sliding-window rate limiting.
func (p *Player) RecordAdminAuthFailure(now time.Time) {
	cutoff := now.Add(-time.Minute)
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := p.adminFailTimes[:0]
	for _, t := range p.adminFailTimes {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	p.adminFailTimes = append(kept, now)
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
		CompactMedia:    p.compactMedia,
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
