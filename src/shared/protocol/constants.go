package protocol

const (
	ProtocolVersion uint8  = 2
	LobbyRoomID     uint32 = 0
	LobbyRoomName          = "Public Lobby"

	BuiltInXRWorldID     = "xr_default"
	BuiltInXRWorldName   = "XR 世界"
	BuiltInDemoWorldID   = "demo_spring_classroom"
	BuiltInCinemaWorldID = "demo_private_cinema"

	BinaryHeaderSize     = 12
	TransformPayloadSize = 28
	MaxPlayerPhotoBytes  = 1024 * 1024
)

// IsBuiltInDemoWorldID reports whether worldID is one of the bundled built-in 3D worlds.
func IsBuiltInDemoWorldID(worldID string) bool {
	return worldID == BuiltInDemoWorldID || worldID == BuiltInCinemaWorldID
}

// ClientType identifies the type of connecting client.
type ClientType uint8

const (
	ClientTypeHeadless ClientType = 0
	ClientTypeXR       ClientType = 1
	ClientTypeDesktop  ClientType = 2
)

func (c ClientType) String() string {
	switch c {
	case ClientTypeHeadless:
		return "Headless"
	case ClientTypeXR:
		return "XR"
	case ClientTypeDesktop:
		return "Desktop"
	default:
		return "Unknown"
	}
}

// Binary message types carried inside the 12-byte binary frame header.
const (
	MsgTransform uint8 = 0x01
	MsgVMCOSC    uint8 = 0x02
	MsgVoice     uint8 = 0x03
)

// Flags bitmask for binary frame headers.
const (
	FlagNone       uint16 = 0x0000
	FlagVoiceOpus  uint16 = 0x0001
	FlagVoicePCM16 uint16 = 0x0002
	FlagPackedVMC  uint16 = 0x0200
	FlagPoseDelta  uint16 = 0x0400
	FlagEncrypted  uint16 = 0x0100
)

// Signaling JSON message type names.
const (
	TypeHello             = "hello"
	TypeWelcome           = "welcome"
	TypePlayerJoin        = "player_join"
	TypePlayerLeave       = "player_leave"
	TypeAvatarUpdate      = "avatar_update"
	TypeAvatarUpdated     = "avatar_updated"
	TypeChat              = "chat"
	TypePing              = "ping"
	TypePong              = "pong"
	TypeError             = "error"
	TypeRoomList          = "room_list"
	TypeRoomCreate        = "room_create"
	TypeRoomUpdate        = "room_update"
	TypeRoomUpdated       = "room_updated"
	TypeRoomDelete        = "room_delete"
	TypeRoomDeleted       = "room_deleted"
	TypeAnnouncement      = "server_announcement"
	TypeRoomsUpdated      = "rooms_updated"
	TypeRoomSwitch        = "room_switch"
	TypeRoomSwitched      = "room_switched"
	TypeSeatSelect        = "seat_select"
	TypeSeatUpdated       = "seat_updated"
	TypeRoomLayoutUpdate  = "room_layout_update"
	TypeRoomLayoutUpdated = "room_layout_updated"
	TypePlayerRoleUpdate  = "player_role_update"
	TypePlayerRoleUpdated = "player_role_updated"
	TypeRoomWorldUpdate   = "room_world_update"
	TypeRoomWorldUpdated  = "room_world_updated"
	TypeXRWorldSync       = "xr_world_sync"
	TypeWorldSubscribe    = "world_subscribe"
	TypePlayerPhoto       = "player_photo"
	TypePlayerStatus      = "player_status"
	TypeRoomJoin          = "room_join"
	TypeRoomLeave         = "room_leave"
	TypeRoomLeft          = "room_left"
	TypeDMSend            = "dm_send"
	TypeDMMessage         = "dm_message"
	TypeDMAck             = "dm_ack"
	TypePresenceQuery     = "presence_query"
	TypePresenceResult    = "presence_result"
	TypePresenceSubscribe = "presence_subscribe"
	TypePresenceUpdate    = "presence_update"
	TypeWorldList         = "world_list"
	TypeWorldsUpdated     = "worlds_updated"
	TypeWorldCreate       = "world_create"
	TypeWorldCreated      = "world_created"
	TypeWorldUpdate       = "world_update"
	TypeWorldUpdated      = "world_updated"
	TypeWorldDelete       = "world_delete"
	TypeWorldDeleted      = "world_deleted"
	TypeAdminAuth         = "admin_auth"
	TypeAdminAuthResult   = "admin_auth_result"
	TypeFriendListSync    = "friend_list_sync"
	TypeBrowserControl    = "browser_control"
	TypeBrowserState      = "browser_state"
)

const (
	MaxBrowserURLLen     = 2048
	MaxBrowserTitleRunes = 160

	BrowserActionTakeControl    = "take_control"
	BrowserActionReleaseControl = "release_control"
	BrowserActionNavigate       = "navigate"
	BrowserActionPlay           = "play"
	BrowserActionPause          = "pause"
	BrowserActionSeek           = "seek"
	BrowserActionHeartbeat      = "heartbeat"
	BrowserActionClose          = "close"
)

const (
	SessionModeRoom   = "room"
	SessionModeSocial = "social"

	MaxDirectMessageRunes = 2000
	MaxPresenceQueryUUIDs = 128
)

const (
	PlayerStatusThinking     = "thinking"
	DefaultPlayerStatusTTLMs = 30000
	MinPlayerStatusTTLMs     = 1000
	MaxPlayerStatusTTLMs     = 120000
	MaxPlayerStatusTextRunes = 64
)

const DiscoveryProbeMagic = "VRM_LAN_DISCOVER_V1"
