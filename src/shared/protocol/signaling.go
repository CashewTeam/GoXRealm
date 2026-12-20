package protocol

import "encoding/json"

// Envelope is the common JSON wrapper for WebSocket text signaling messages.
type Envelope struct {
	Type string          `json:"type"`
	Seq  uint32          `json:"seq,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// MarshalEnvelope encodes a typed signaling payload into a JSON envelope.
func MarshalEnvelope(msgType string, seq uint32, data any) ([]byte, error) {
	var raw json.RawMessage
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	return json.Marshal(Envelope{
		Type: msgType,
		Seq:  seq,
		Data: raw,
	})
}

type HelloData struct {
	CompactMedia    bool       `json:"compactMedia,omitempty"`
	ProtocolVersion uint8      `json:"protocolVersion"`
	UUID            string     `json:"uuid"`
	Name            string     `json:"name"`
	ClientType      ClientType `json:"clientType"`
	RoomID          uint32     `json:"roomId"`
	AvatarHash      string     `json:"avatarHash"`
	ClientPubKey    string     `json:"clientPubKey,omitempty"`
	RoomAuth        string     `json:"roomAuth,omitempty"`
	Mode            string     `json:"mode,omitempty"`
	FriendUUIDs     []string   `json:"friendUuids,omitempty"`
	InviteCode      string     `json:"inviteCode,omitempty"`
}

type WorldInfo struct {
	WorldID                  string         `json:"worldId"`
	Name                     string         `json:"name"`
	Description              string         `json:"description,omitempty"`
	WorldType                RoomWorldType  `json:"worldType"`
	BuiltIn                  bool           `json:"builtIn,omitempty"`
	IsBuiltInDemo            bool           `json:"isBuiltInDemo,omitempty"`
	AutoCreatePersistentRoom bool           `json:"autoCreatePersistentRoom,omitempty"`
	DefaultMaxPlayers        int            `json:"defaultMaxPlayers,omitempty"`
	DefaultLayoutType        RoomLayoutType `json:"defaultLayoutType,omitempty"`
	DefaultRoundRadius       float32        `json:"defaultRoundRadius,omitempty"`
	WorldAssetHash           string         `json:"worldAssetHash,omitempty"`
	WorldAssetSize           int64          `json:"worldAssetSize,omitempty"`
	WorldAssetPlainSize      int64          `json:"worldAssetPlainSize,omitempty"`
	WorldAssetName           string         `json:"worldAssetName,omitempty"`
	WorldAssetKind           string         `json:"worldAssetKind,omitempty"`
	WorldAssetScene          string         `json:"worldAssetScene,omitempty"`
	WorldAssetURL            string         `json:"worldAssetUrl,omitempty"`
	WorldGlbHash             string         `json:"worldGlbHash,omitempty"`
	WorldGlbSize             int64          `json:"worldGlbSize,omitempty"`
	WorldRotationDeg         *[3]float32    `json:"worldRotationDeg,omitempty"`
	CoverHash                string         `json:"coverHash,omitempty"`
	CoverURL                 string         `json:"coverUrl,omitempty"`
	VisibleRoomCount         int            `json:"visibleRoomCount"`
	PublicRoomCount          int            `json:"publicRoomCount"`
	FriendPrivateRoomCount   int            `json:"friendPrivateRoomCount,omitempty"`
	OnlinePlayerCount        int            `json:"onlinePlayerCount"`
}

type WorldsResponse struct {
	Worlds []WorldInfo `json:"worlds"`
}

type WorldsUpdatedData struct {
	Worlds         []WorldInfo `json:"worlds"`
	DeletedWorldID string      `json:"deletedWorldId,omitempty"`
}

type WorldCreateRequest struct {
	WorldID                  string          `json:"worldId,omitempty"`
	Name                     string          `json:"name"`
	Description              string          `json:"description,omitempty"`
	AutoCreatePersistentRoom *bool           `json:"autoCreatePersistentRoom,omitempty"`
	DefaultMaxPlayers        int             `json:"defaultMaxPlayers,omitempty"`
	DefaultLayoutType        *RoomLayoutType `json:"defaultLayoutType,omitempty"`
	DefaultRoundRadius       *float32        `json:"defaultRoundRadius,omitempty"`
	WorldAssetHash           string          `json:"worldAssetHash,omitempty"`
	WorldGlbHash             string          `json:"worldGlbHash,omitempty"`
	WorldRotationDeg         *[3]float32     `json:"worldRotationDeg,omitempty"`
	CoverHash                string          `json:"coverHash,omitempty"`
}

type WorldUpdateRequest struct {
	WorldID                  string          `json:"worldId"`
	Name                     string          `json:"name,omitempty"`
	Description              *string         `json:"description,omitempty"`
	AutoCreatePersistentRoom *bool           `json:"autoCreatePersistentRoom,omitempty"`
	DefaultMaxPlayers        int             `json:"defaultMaxPlayers,omitempty"`
	DefaultLayoutType        *RoomLayoutType `json:"defaultLayoutType,omitempty"`
	DefaultRoundRadius       *float32        `json:"defaultRoundRadius,omitempty"`
	WorldAssetHash           string          `json:"worldAssetHash,omitempty"`
	WorldGlbHash             string          `json:"worldGlbHash,omitempty"`
	ClearWorldGlb            bool            `json:"clearWorldGlb,omitempty"`
	WorldRotationDeg         *[3]float32     `json:"worldRotationDeg,omitempty"`
	CoverHash                string          `json:"coverHash,omitempty"`
	ClearCover               bool            `json:"clearCover,omitempty"`
}

type WorldDeleteRequest struct {
	WorldID string `json:"worldId"`
}

type WorldCreatedData struct {
	World WorldInfo `json:"world"`
}

type WorldUpdatedData struct {
	World WorldInfo `json:"world"`
}

type WorldDeletedData struct {
	WorldID string `json:"worldId"`
}

type AdminAuthRequest struct {
	AdminAuth string `json:"adminAuth"`
}

type AdminAuthResultData struct {
	OK         bool   `json:"ok"`
	WorldAdmin bool   `json:"worldAdmin"`
	Message    string `json:"message,omitempty"`
}

type FriendListSyncRequest struct {
	FriendUUIDs []string `json:"friendUuids"`
}

type RoomInfo struct {
	RoomID              uint32         `json:"roomId"`
	WorldID             string         `json:"worldId,omitempty"`
	WorldName           string         `json:"worldName,omitempty"`
	Name                string         `json:"name"`
	Visibility          RoomVisibility `json:"visibility,omitempty"`
	InviteCode          string         `json:"inviteCode,omitempty"`
	CreatorUUID         string         `json:"creatorUuid,omitempty"`
	CreatorName         string         `json:"creatorName,omitempty"`
	FriendHintNames     []string       `json:"friendHintNames,omitempty"`
	LayoutType          RoomLayoutType `json:"layoutType"`
	RoundRadius         float32        `json:"roundRadius,omitempty"`
	WorldType           RoomWorldType  `json:"worldType"`
	WorldOwnerPlayerID  uint32         `json:"worldOwnerPlayerId,omitempty"`
	WorldOwnerName      string         `json:"worldOwnerName,omitempty"`
	WorldAssetHash      string         `json:"worldAssetHash,omitempty"`
	WorldAssetSize      int64          `json:"worldAssetSize,omitempty"`
	WorldAssetPlainSize int64          `json:"worldAssetPlainSize,omitempty"`
	WorldAssetName      string         `json:"worldAssetName,omitempty"`
	WorldAssetKind      string         `json:"worldAssetKind,omitempty"`
	WorldAssetScene     string         `json:"worldAssetScene,omitempty"`
	WorldAssetEncrypted bool           `json:"worldAssetEncrypted,omitempty"`
	WorldAssetIV        string         `json:"worldAssetIv,omitempty"`
	WorldAssetPlainHash string         `json:"worldAssetPlainHash,omitempty"`
	WorldAssetPskIV     string         `json:"worldAssetPskIv,omitempty"`
	WorldAssetURL       string         `json:"worldAssetUrl,omitempty"`
	WorldGlbHash        string         `json:"worldGlbHash,omitempty"`
	WorldGlbSize        int64          `json:"worldGlbSize,omitempty"`
	WorldGlbIV          string         `json:"worldGlbIv,omitempty"`
	WorldRotationDeg    *[3]float32    `json:"worldRotationDeg,omitempty"`
	CoverHash           string         `json:"coverHash,omitempty"`
	CoverURL            string         `json:"coverUrl,omitempty"`
	Persistent          bool           `json:"persistent,omitempty"`
	IsBuiltInDemo       bool           `json:"isBuiltInDemo,omitempty"`
	PlayerCount         int            `json:"playerCount,omitempty"`
	MaxPlayers          int            `json:"maxPlayers,omitempty"`
}

type WorldAssetInfoResponse struct {
	Hash      string `json:"hash"`
	Size      int64  `json:"size"`
	PlainSize int64  `json:"plainSize"`
	Name      string `json:"name,omitempty"`
	AssetKind string `json:"assetKind,omitempty"`
	SceneName string `json:"sceneName,omitempty"`
	Encrypted bool   `json:"encrypted"`
	Format    string `json:"format"`
	ChunkSize uint32 `json:"chunkSize,omitempty"`
	PlainHash string `json:"plainHash,omitempty"`
	PskIV     string `json:"pskIv,omitempty"`
}

type PlayerState struct {
	CompactMedia    bool       `json:"compactMedia,omitempty"`
	PlayerID        uint32     `json:"playerId"`
	UUID            string     `json:"uuid"`
	Name            string     `json:"name"`
	ClientType      ClientType `json:"clientType"`
	IsAdmin         bool       `json:"isAdmin,omitempty"`
	SeatIndex       int        `json:"seatIndex,omitempty"`
	AvatarHash      string     `json:"avatarHash"`
	AvatarEncrypted bool       `json:"avatarEncrypted,omitempty"`
	AvatarIV        string     `json:"avatarIv,omitempty"`
	Transform       Transform  `json:"transform"`
}

type Announcement struct {
	Enabled bool   `json:"enabled"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

type WelcomeData struct {
	CompactMedia         bool              `json:"compactMedia,omitempty"`
	Announcement         *Announcement     `json:"announcement,omitempty"`
	PlayerID             uint32            `json:"playerId"`
	UUID                 string            `json:"uuid"`
	IsAdmin              bool              `json:"isAdmin,omitempty"`
	AdminPasswordEnabled bool              `json:"adminPasswordEnabled,omitempty"`
	InRoom               bool              `json:"inRoom,omitempty"`
	SessionToken         string            `json:"sessionToken,omitempty"`
	ServerPubKey         string            `json:"serverPubKey,omitempty"`
	RoomKeyEnc           string            `json:"roomKeyEnc,omitempty"`
	Room                 RoomInfo          `json:"room"`
	SeatIndex            int               `json:"seatIndex,omitempty"`
	SpawnTransform       Transform         `json:"spawnTransform"`
	Players              []PlayerState     `json:"players"`
	Browser              *BrowserStateData `json:"browser,omitempty"`
}

type PlayerJoinData = PlayerState

type PlayerLeaveData struct {
	PlayerID uint32 `json:"playerId"`
	UUID     string `json:"uuid,omitempty"`
	Reason   string `json:"reason"`
}

type AvatarUpdateData struct {
	AvatarHash string `json:"avatarHash"`
	FileName   string `json:"fileName,omitempty"`
	FileSize   int64  `json:"fileSize,omitempty"`
	Encrypted  bool   `json:"encrypted,omitempty"`
	IV         string `json:"iv,omitempty"`
}

type AvatarUpdatedData struct {
	PlayerID   uint32 `json:"playerId"`
	UUID       string `json:"uuid,omitempty"`
	AvatarHash string `json:"avatarHash"`
	Encrypted  bool   `json:"encrypted,omitempty"`
	IV         string `json:"iv,omitempty"`
}

type ChatRequestData struct {
	Text      string `json:"text"`
	Encrypted bool   `json:"encrypted,omitempty"`
	IV        string `json:"iv,omitempty"`
}

type ChatBroadcastData struct {
	PlayerID  uint32 `json:"playerId"`
	UUID      string `json:"uuid,omitempty"`
	Name      string `json:"name"`
	Text      string `json:"text"`
	Encrypted bool   `json:"encrypted,omitempty"`
	IV        string `json:"iv,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

type PlayerPhotoRequestData struct {
	PhotoID   string `json:"photoId,omitempty"`
	MimeType  string `json:"mimeType,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	ImageB64  string `json:"imageB64"`
	Encrypted bool   `json:"encrypted,omitempty"`
	IV        string `json:"iv,omitempty"`
}

type PlayerPhotoBroadcastData struct {
	PhotoID   string `json:"photoId"`
	PlayerID  uint32 `json:"playerId"`
	UUID      string `json:"uuid,omitempty"`
	Name      string `json:"name"`
	MimeType  string `json:"mimeType"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	ImageB64  string `json:"imageB64"`
	Encrypted bool   `json:"encrypted,omitempty"`
	IV        string `json:"iv,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

type PlayerStatusRequestData struct {
	Status string `json:"status"`
	Text   string `json:"text,omitempty"`
	TTLMs  int64  `json:"ttlMs,omitempty"`
}

type PlayerStatusBroadcastData struct {
	PlayerID  uint32 `json:"playerId"`
	UUID      string `json:"uuid,omitempty"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Text      string `json:"text,omitempty"`
	TTLMs     int64  `json:"ttlMs,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

type PingData struct {
	T int64 `json:"t"`
}

type PongData struct {
	T int64 `json:"t"`
}

type ErrorData struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type HealthResponse struct {
	Status          string `json:"status"`
	ServerName      string `json:"serverName"`
	Version         string `json:"version"`
	PasswordEnabled bool   `json:"passwordEnabled"`
	OnlinePlayers   int    `json:"onlinePlayers"`
}

type RoomsResponse struct {
	Rooms []RoomInfo `json:"rooms"`
}

type RoomCreateRequest struct {
	WorldID     string          `json:"worldId,omitempty"`
	Name        string          `json:"name"`
	Visibility  RoomVisibility  `json:"visibility,omitempty"`
	Persistent  *bool           `json:"persistent,omitempty"`
	MaxPlayers  int             `json:"maxPlayers,omitempty"`
	LayoutType  *RoomLayoutType `json:"layoutType,omitempty"`
	RoundRadius *float32        `json:"roundRadius,omitempty"`
	WorldType   *RoomWorldType  `json:"worldType,omitempty"`
}

type RoomUpdateRequest struct {
	RoomID      uint32          `json:"roomId"`
	Name        string          `json:"name"`
	Visibility  *RoomVisibility `json:"visibility,omitempty"`
	MaxPlayers  int             `json:"maxPlayers,omitempty"`
	LayoutType  *RoomLayoutType `json:"layoutType,omitempty"`
	RoundRadius *float32        `json:"roundRadius,omitempty"`
	WorldType   *RoomWorldType  `json:"worldType,omitempty"`
}

type RoomUpdatedData struct {
	Room RoomInfo `json:"room"`
}

type RoomDeleteRequest struct {
	RoomID uint32 `json:"roomId"`
}

type RoomDeletedData struct {
	RoomID uint32 `json:"roomId"`
}

type RoomsUpdatedData struct {
	Rooms         []RoomInfo `json:"rooms"`
	DeletedRoomID uint32     `json:"deletedRoomId,omitempty"`
}

type RoomSwitchRequest struct {
	RoomID     uint32 `json:"roomId"`
	InviteCode string `json:"inviteCode,omitempty"`
}

type RoomSwitchedData struct {
	Room           RoomInfo          `json:"room"`
	IsAdmin        *bool             `json:"isAdmin,omitempty"`
	SeatIndex      int               `json:"seatIndex,omitempty"`
	SpawnTransform Transform         `json:"spawnTransform"`
	Players        []PlayerState     `json:"players"`
	RoomKeyEnc     string            `json:"roomKeyEnc,omitempty"`
	Browser        *BrowserStateData `json:"browser,omitempty"`
}

type SeatSelectRequest struct {
	SeatIndex int `json:"seatIndex"`
}

type SeatUpdatedData struct {
	PlayerID  uint32    `json:"playerId"`
	SeatIndex int       `json:"seatIndex"`
	Transform Transform `json:"transform"`
}

type RoomLayoutUpdateRequest struct {
	LayoutType  RoomLayoutType `json:"layoutType"`
	RoundRadius *float32       `json:"roundRadius,omitempty"`
}

type PlayerSeatAssignment struct {
	PlayerID  uint32    `json:"playerId"`
	SeatIndex int       `json:"seatIndex"`
	Transform Transform `json:"transform"`
}

type RoomLayoutUpdatedData struct {
	RoomID      uint32                 `json:"roomId"`
	LayoutType  RoomLayoutType         `json:"layoutType"`
	RoundRadius float32                `json:"roundRadius,omitempty"`
	Seats       []PlayerSeatAssignment `json:"seats"`
}

type PlayerRoleUpdateRequest struct {
	PlayerID uint32 `json:"playerId,omitempty"`
	UUID     string `json:"uuid,omitempty"`
	IsAdmin  bool   `json:"isAdmin"`
}

type PlayerRoleUpdatedData struct {
	PlayerID uint32 `json:"playerId"`
	UUID     string `json:"uuid,omitempty"`
	IsAdmin  bool   `json:"isAdmin"`
}

type XRMeshChunkData struct {
	ID         string     `json:"id"`
	Transform  Transform  `json:"transform"`
	Bounds     [3]float32 `json:"bounds,omitempty"`
	PayloadB64 string     `json:"payloadB64"`
}

type RoomWorldUpdateRequest struct {
	Action         string        `json:"action,omitempty"`
	WorldType      RoomWorldType `json:"worldType"`
	WorldAssetHash string        `json:"worldAssetHash,omitempty"`
}

type RoomWorldUpdatedData struct {
	RoomID              uint32                 `json:"roomId"`
	WorldType           RoomWorldType          `json:"worldType"`
	WorldEpoch          uint64                 `json:"worldEpoch,omitempty"`
	WorldOwnerPlayerID  uint32                 `json:"worldOwnerPlayerId,omitempty"`
	WorldOwnerName      string                 `json:"worldOwnerName,omitempty"`
	WorldAssetHash      string                 `json:"worldAssetHash,omitempty"`
	WorldAssetSize      int64                  `json:"worldAssetSize,omitempty"`
	WorldAssetPlainSize int64                  `json:"worldAssetPlainSize,omitempty"`
	WorldAssetName      string                 `json:"worldAssetName,omitempty"`
	WorldAssetKind      string                 `json:"worldAssetKind,omitempty"`
	WorldAssetScene     string                 `json:"worldAssetScene,omitempty"`
	WorldAssetEncrypted bool                   `json:"worldAssetEncrypted,omitempty"`
	WorldAssetIV        string                 `json:"worldAssetIv,omitempty"`
	WorldAssetPlainHash string                 `json:"worldAssetPlainHash,omitempty"`
	WorldAssetPskIV     string                 `json:"worldAssetPskIv,omitempty"`
	WorldAssetURL       string                 `json:"worldAssetUrl,omitempty"`
	WorldGlbHash        string                 `json:"worldGlbHash,omitempty"`
	WorldGlbSize        int64                  `json:"worldGlbSize,omitempty"`
	WorldGlbIV          string                 `json:"worldGlbIv,omitempty"`
	WorldRotationDeg    *[3]float32            `json:"worldRotationDeg,omitempty"`
	Seats               []PlayerSeatAssignment `json:"seats,omitempty"`
}

type XRWorldSyncData struct {
	RoomID      uint32            `json:"roomId"`
	Revision    uint64            `json:"revision"`
	WorldEpoch  uint64            `json:"worldEpoch,omitempty"`
	Reset       bool              `json:"reset"`
	BatchIndex  int               `json:"batchIndex,omitempty"`
	BatchCount  int               `json:"batchCount,omitempty"`
	TotalChunks int               `json:"totalChunks,omitempty"`
	MeshUpserts []XRMeshChunkData `json:"meshUpserts,omitempty"`
	MeshRemoved []string          `json:"meshRemoved,omitempty"`
}

type WorldSubscribeRequest struct {
	Subscribed bool `json:"subscribed"`
}

type DiscoveryInfo struct {
	Name            string `json:"name"`
	Version         string `json:"version"`
	Host            string `json:"host,omitempty"`
	Port            int    `json:"port"`
	TLS             bool   `json:"tls"`
	PasswordEnabled bool   `json:"passwordEnabled"`
	Players         int    `json:"players"`
	MaxPlayers      int    `json:"maxPlayers"`
}

type RoomJoinRequest struct {
	RoomID     uint32 `json:"roomId"`
	InviteCode string `json:"inviteCode,omitempty"`
}

type RoomLeftData struct {
	RoomID uint32 `json:"roomId"`
	Reason string `json:"reason,omitempty"`
}

type DMSendRequest struct {
	ClientMsgID string `json:"clientMsgId,omitempty"`
	TargetUUID  string `json:"targetUuid"`
	Text        string `json:"text"`
	Encrypted   bool   `json:"encrypted,omitempty"`
	IV          string `json:"iv,omitempty"`
}

type DMMessageData struct {
	MessageID   string `json:"messageId"`
	ClientMsgID string `json:"clientMsgId,omitempty"`
	FromUUID    string `json:"fromUuid"`
	FromName    string `json:"fromName"`
	TargetUUID  string `json:"targetUuid"`
	Text        string `json:"text"`
	Encrypted   bool   `json:"encrypted,omitempty"`
	IV          string `json:"iv,omitempty"`
	Timestamp   int64  `json:"timestamp"`
}

type DMAckData struct {
	MessageID   string `json:"messageId,omitempty"`
	ClientMsgID string `json:"clientMsgId,omitempty"`
	TargetUUID  string `json:"targetUuid"`
	Delivered   bool   `json:"delivered"`
	Reason      string `json:"reason,omitempty"`
	Timestamp   int64  `json:"timestamp"`
}

type PresenceQueryRequest struct {
	UUIDs []string `json:"uuids"`
}

type UserPresence struct {
	UUID          string     `json:"uuid"`
	Online        bool       `json:"online"`
	Name          string     `json:"name,omitempty"`
	ClientType    ClientType `json:"clientType,omitempty"`
	InRoom        bool       `json:"inRoom,omitempty"`
	RoomID        uint32     `json:"roomId,omitempty"`
	RoomName      string     `json:"roomName,omitempty"`
	WorldID       string     `json:"worldId,omitempty"`
	WorldName     string     `json:"worldName,omitempty"`
	IsPrivateRoom bool       `json:"isPrivateRoom,omitempty"`
	CanDirectJoin bool       `json:"canDirectJoin,omitempty"`
}

type PresenceResultData struct {
	Users []UserPresence `json:"users"`
}

type PresenceSubscribeRequest struct {
	UUIDs []string `json:"uuids"`
}

type PresenceUpdateData struct {
	User UserPresence `json:"user"`
}

type BrowserControlRequest struct {
	RoomID       *uint32 `json:"roomId,omitempty"` // Optional for older clients. Room 0 is the lobby.
	Action       string  `json:"action"`           // "take_control" | "release_control" | "navigate" | "play" | "pause" | "seek" | "heartbeat" | "close"
	URL          string  `json:"url,omitempty"`
	Title        string  `json:"title,omitempty"`
	HasVideo     bool    `json:"hasVideo,omitempty"`
	IsLive       bool    `json:"isLive,omitempty"`
	Playing      bool    `json:"playing,omitempty"`
	PositionSec  float64 `json:"positionSec,omitempty"`
	DurationSec  float64 `json:"durationSec,omitempty"`
	PlaybackRate float64 `json:"playbackRate,omitempty"`
}

type BrowserStateData struct {
	RoomID             uint32  `json:"roomId"`
	Active             bool    `json:"active"`
	Revision           uint64  `json:"revision"`
	ControllerPlayerID uint32  `json:"controllerPlayerId,omitempty"`
	ControllerName     string  `json:"controllerName,omitempty"`
	URL                string  `json:"url,omitempty"`
	Title              string  `json:"title,omitempty"`
	HasVideo           bool    `json:"hasVideo,omitempty"`
	IsLive             bool    `json:"isLive,omitempty"`
	Playing            bool    `json:"playing,omitempty"`
	PositionSec        float64 `json:"positionSec,omitempty"`
	DurationSec        float64 `json:"durationSec,omitempty"`
	PlaybackRate       float64 `json:"playbackRate,omitempty"`
	ServerTimeMs       int64   `json:"serverTimeMs,omitempty"`
}
