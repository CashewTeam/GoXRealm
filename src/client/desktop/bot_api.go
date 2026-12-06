package desktop

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	clientcore "vrmlanserver/src/client/core"
	"vrmlanserver/src/shared/protocol"
)

const (
	maxBotEventHistory      = 500
	maxBotChatHistory       = 200
	maxBotTranscriptHistory = 100
	maxBotVRMAFileSize      = 30 * 1024 * 1024
	maxBotVRMFileSize       = 100 * 1024 * 1024
	maxBotWAVFileSize       = 20 * 1024 * 1024
	maxTempVRMAEntries      = 16
)

type botEvent struct {
	Seq       uint64 `json:"seq"`
	Topic     string `json:"topic"`
	Type      string `json:"type"`
	Timestamp int64  `json:"timestamp"`
	Data      any    `json:"data,omitempty"`
}

type botChatRecord struct {
	PlayerID    uint32                 `json:"playerId"`
	Name        string                 `json:"name"`
	Text        string                 `json:"text"`
	Timestamp   int64                  `json:"timestamp"`
	IsSelf      bool                   `json:"isSelf"`
	RoomID      uint32                 `json:"roomId"`
	SeatIndex   int                    `json:"seatIndex,omitempty"`
	NearbyWorld *botNearbyWorldContext `json:"nearbyWorld,omitempty"`
}

type tempVRMAEntry struct {
	Token     string
	Path      string
	Name      string
	CreatedAt time.Time
}

func parseTopicFilter(raw []string) (map[string]bool, bool) {
	topicMap := make(map[string]bool, len(raw))
	all := false
	for _, t := range raw {
		norm := strings.ToLower(strings.TrimSpace(t))
		if norm == "" {
			continue
		}
		if norm == "all" || norm == "*" {
			all = true
			continue
		}
		topicMap[norm] = true
	}
	return topicMap, all
}

func parseQueryBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes":
		return true
	default:
		return false
	}
}

func botEventIsSelf(ev botEvent) bool {
	switch d := ev.Data.(type) {
	case botChatRecord:
		return d.IsSelf
	case *botChatRecord:
		return d != nil && d.IsSelf
	case botVoiceTranscript:
		return d.IsSelf
	case *botVoiceTranscript:
		return d != nil && d.IsSelf
	case botPhotoRecord:
		return false
	case *botPhotoRecord:
		return false
	case map[string]any:
		v, _ := d["isSelf"].(bool)
		return v
	default:
		return false
	}
}

type botWSClient struct {
	conn        *websocket.Conn
	topics      map[string]bool
	all         bool
	excludeSelf bool
	sendCh      chan []byte
	dropped     atomic.Uint64
	done        chan struct{}
	once        sync.Once
}

func newBotWSClient(conn *websocket.Conn, topics []string, excludeSelf bool) *botWSClient {
	conn.SetReadLimit(1 << 20)
	topicMap, all := parseTopicFilter(topics)
	if !all && len(topicMap) == 0 {
		topicMap["chat"] = true
		topicMap["players"] = true
		topicMap["lifecycle"] = true
	}
	return &botWSClient{
		conn:        conn,
		topics:      topicMap,
		all:         all,
		excludeSelf: excludeSelf,
		sendCh:      make(chan []byte, maxBotEventHistory+64),
		done:        make(chan struct{}),
	}
}

func (c *botWSClient) wants(topic string) bool {
	if c.all {
		return true
	}
	return c.topics[strings.ToLower(topic)]
}

func (c *botWSClient) wantsEvent(ev botEvent) bool {
	if !c.wants(ev.Topic) {
		return false
	}
	if c.excludeSelf && botEventIsSelf(ev) {
		return false
	}
	return true
}

func (c *botWSClient) topicList() []string {
	if c.all {
		return []string{"*"}
	}
	out := make([]string, 0, len(c.topics))
	for k := range c.topics {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (c *botWSClient) sendRaw(raw []byte) {
	select {
	case <-c.done:
	case c.sendCh <- raw:
	default:
		c.dropped.Add(1)
	}
}

func (c *botWSClient) sendJSON(v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.sendRaw(raw)
}

func (c *botWSClient) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.Close(websocket.StatusNormalClosure, "bot_ws_close")
	})
}

func (c *botWSClient) writeLoop(ctx context.Context) {
	defer c.close()
	for {
		if dropped := c.dropped.Swap(0); dropped > 0 {
			lagRaw, err := json.Marshal(map[string]any{
				"topic":     "lifecycle",
				"type":      "lagged",
				"timestamp": time.Now().UnixMilli(),
				"data": map[string]any{
					"dropped": dropped,
					"hint":    "resync via GET /api/v1/bot/events?sinceSeq=<lastSeq>",
				},
			})
			if err == nil {
				wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				wErr := c.conn.Write(wctx, websocket.MessageText, lagRaw)
				cancel()
				if wErr != nil {
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case msg := <-c.sendCh:
			wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := c.conn.Write(wctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// botAPIGateway serves the loopback-only, Bearer-authenticated HTTP REST + WebSocket automation API.
type botAPIGateway struct {
	bridge    *localBridge
	mux       *http.ServeMux
	gatewayID string

	mu         sync.Mutex
	listener   net.Listener
	httpSrv    *http.Server
	listenAddr string

	stateMu       sync.RWMutex
	seqCounter    atomic.Uint64
	events        []botEvent
	chats         []botChatRecord
	transcripts   []botVoiceTranscript
	speakingUntil map[uint32]time.Time

	wsMu      sync.Mutex
	wsClients map[*botWSClient]struct{}

	vrmaMu         sync.Mutex
	vrmaOrder      []string
	vrmaFiles      map[string]tempVRMAEntry
	worldSemantics *botWorldSemanticIndex
	photoStore     *botPhotoStore
	thinkingActive atomic.Bool
}

func generateBotGatewayID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("gw-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func newBotAPIGateway(bridge *localBridge) *botAPIGateway {
	photoDir := filepath.Join(".", "cache", "bot_photos")
	if bridge != nil && strings.TrimSpace(bridge.botConfigPath) != "" {
		photoDir = filepath.Join(filepath.Dir(bridge.botConfigPath), "cache", "bot_photos")
	}
	g := &botAPIGateway{
		bridge:         bridge,
		gatewayID:      generateBotGatewayID(),
		speakingUntil:  make(map[uint32]time.Time),
		wsClients:      make(map[*botWSClient]struct{}),
		vrmaFiles:      make(map[string]tempVRMAEntry),
		worldSemantics: newBotWorldSemanticIndex(),
		photoStore:     newBotPhotoStore(photoDir),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/bot/state", g.handleStateGet)
	mux.HandleFunc("GET /api/v1/bot/events", g.handleEventsGet)
	mux.HandleFunc("GET /api/v1/bot/world/semantics", g.handleWorldSemanticsGet)
	mux.HandleFunc("GET /api/v1/bot/photos", g.handlePhotosGet)
	mux.HandleFunc("GET /api/v1/bot/photos/{id}", g.handlePhotoDownload)
	mux.HandleFunc("POST /api/v1/bot/photos/ack", g.handlePhotosAckPost)
	mux.HandleFunc("POST /api/v1/bot/session", g.handleSessionPost)
	mux.HandleFunc("POST /api/v1/bot/seat", g.handleSeatPost)
	mux.HandleFunc("POST /api/v1/bot/avatar", g.handleAvatarPost)
	mux.HandleFunc("POST /api/v1/bot/motion/move", g.handleMotionMovePost)
	mux.HandleFunc("POST /api/v1/bot/motion/action", g.handleMotionActionPost)
	mux.HandleFunc("POST /api/v1/bot/expression", g.handleExpressionPost)
	mux.HandleFunc("POST /api/v1/bot/vrma", g.handleVrmaPost)
	mux.HandleFunc("POST /api/v1/bot/chat", g.handleChatPost)
	mux.HandleFunc("POST /api/v1/bot/status", g.handleStatusPost)
	mux.HandleFunc("GET /api/v1/bot/voice/utterances", g.handleVoiceUtterancesGet)
	mux.HandleFunc("GET /api/v1/bot/voice/utterances/{id}", g.handleVoiceUtteranceDownload)
	mux.HandleFunc("POST /api/v1/bot/voice/speak", g.handleVoiceSpeakPost)
	mux.HandleFunc("POST /api/v1/bot/voice/stop", g.handleVoiceStopPost)
	mux.HandleFunc("GET /api/v1/bot/vision", g.handleVisionGet)
	mux.HandleFunc("POST /mcp", g.handleMCP)
	mux.HandleFunc("DELETE /mcp", g.handleMCPDelete)
	mux.HandleFunc("/api/v1/bot/ws", g.handleBotWS)
	g.mux = mux
	return g
}

// Handler returns the HTTP handler wrapped with Bearer token authentication (no permissive CORS).
func (g *botAPIGateway) Handler() http.Handler {
	return g.requireAuth(g.mux)
}

func (g *botAPIGateway) Start(addr string) (string, error) {
	normAddr, err := validateLoopbackListenAddr(addr)
	if err != nil {
		return "", err
	}

	g.mu.Lock()
	if g.httpSrv != nil {
		cur := g.listenAddr
		g.mu.Unlock()
		return cur, nil
	}
	ln, err := net.Listen("tcp", normAddr)
	if err != nil {
		g.mu.Unlock()
		return "", fmt.Errorf("监听 Bot 网关 %s 失败: %w", normAddr, err)
	}
	srv := &http.Server{
		Handler:           g.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	boundAddr := ln.Addr().String()
	g.listener = ln
	g.httpSrv = srv
	g.listenAddr = boundAddr
	g.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Printf("bot api gateway stopped: %v\n", err)
		}
	}()

	g.PublishEvent("lifecycle", "gateway_started", map[string]any{"listenAddr": boundAddr})
	return boundAddr, nil
}

func (g *botAPIGateway) Stop() error {
	g.mu.Lock()
	srv := g.httpSrv
	g.httpSrv = nil
	g.listener = nil
	g.listenAddr = ""
	g.mu.Unlock()

	g.wsMu.Lock()
	clients := make([]*botWSClient, 0, len(g.wsClients))
	for c := range g.wsClients {
		clients = append(clients, c)
	}
	g.wsClients = make(map[*botWSClient]struct{})
	g.wsMu.Unlock()
	for _, c := range clients {
		c.close()
	}

	if srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}

func (g *botAPIGateway) IsRunning() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.httpSrv != nil
}

func (g *botAPIGateway) Addr() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.listenAddr
}

func validateLoopbackListenAddr(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("listenAddr 不能为空")
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", fmt.Errorf("无效监听地址 %q: %w", raw, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return "", fmt.Errorf("无效端口号: %q", portStr)
	}
	hLower := strings.ToLower(strings.Trim(host, "[]"))
	if hLower != "127.0.0.1" && hLower != "localhost" && hLower != "::1" {
		return "", fmt.Errorf("安全策略限制：Bot 网关仅允许绑定回环地址 (127.0.0.1 / localhost / ::1)，拒绝 %q", host)
	}
	return net.JoinHostPort(hLower, strconv.Itoa(port)), nil
}

func validateBotLocalFile(rawPath string, allowedExts []string, maxBytes int64) (string, os.FileInfo, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", nil, errors.New("filePath 不能为空")
	}
	absPath, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", nil, fmt.Errorf("无效文件路径: %w", err)
	}
	ext := strings.ToLower(filepath.Ext(absPath))
	allowed := false
	for _, want := range allowedExts {
		if ext == strings.ToLower(want) {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", nil, fmt.Errorf("不支持的文件扩展名 %q（仅允许 %s）", ext, strings.Join(allowedExts, ", "))
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return "", nil, fmt.Errorf("无法读取本地文件: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", nil, errors.New("路径必须是常规文件")
	}
	if info.Size() <= 0 {
		return "", nil, errors.New("文件内容为空")
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return "", nil, fmt.Errorf("文件大小 %.2f MB 超出 %.2f MB 安全上限", float64(info.Size())/(1024*1024), float64(maxBytes)/(1024*1024))
	}
	return absPath, info, nil
}

func (g *botAPIGateway) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expected := g.bridge.botAuthToken()
		provided := ""

		authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(authHdr) >= 7 && strings.EqualFold(authHdr[:7], "Bearer ") {
			provided = strings.TrimSpace(authHdr[7:])
		} else if r.URL.Path == "/api/v1/bot/ws" {
			provided = strings.TrimSpace(r.URL.Query().Get("token"))
		}

		if expected == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="vrm-bot"`)
			writeBridgeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": "unauthorized: invalid or missing Bearer token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *botAPIGateway) PublishEvent(topic, evType string, data any) uint64 {
	seq := g.seqCounter.Add(1)
	ev := botEvent{
		Seq:       seq,
		Topic:     topic,
		Type:      evType,
		Timestamp: time.Now().UnixMilli(),
		Data:      data,
	}
	raw, marshalErr := json.Marshal(ev)

	// Maintain strict lock order stateMu -> wsMu so WebSocket replay+subscribe is gap-free.
	g.stateMu.Lock()
	g.events = append(g.events, ev)
	if len(g.events) > maxBotEventHistory {
		trim := len(g.events) - maxBotEventHistory
		g.events = append([]botEvent(nil), g.events[trim:]...)
	}
	if marshalErr == nil {
		g.wsMu.Lock()
		for c := range g.wsClients {
			if c.wantsEvent(ev) {
				c.sendRaw(raw)
			}
		}
		g.wsMu.Unlock()
	}
	g.stateMu.Unlock()

	return seq
}

func (g *botAPIGateway) SetRoomWorld(roomID uint32, worldType protocol.RoomWorldType, ownerPlayerID uint32, ownerName string) {
	if g.worldSemantics == nil {
		return
	}
	g.worldSemantics.SetRoomWorld(roomID, worldType, ownerPlayerID, ownerName)
}

func (g *botAPIGateway) ApplyXRWorldSync(ev protocol.XRWorldSyncData) {
	if g.worldSemantics == nil {
		return
	}
	g.worldSemantics.ApplySync(ev)
}

func (g *botAPIGateway) ClearWorldSemantics() {
	if g.worldSemantics == nil {
		return
	}
	g.worldSemantics.Clear()
}

func (g *botAPIGateway) lookupPlayerTransformAndName(playerID uint32, fallbackName string) (protocol.Transform, string, bool) {
	if playerID == 0 || g.bridge == nil || g.bridge.activeClient() == nil {
		return protocol.Transform{}, fallbackName, false
	}
	if selfID := g.bridge.activeClient().PlayerID(); selfID != 0 && playerID == selfID {
		tf, ok := g.bridge.localTransform()
		name := fallbackName
		for _, p := range g.bridge.activeClient().Players() {
			if p.PlayerID == playerID && p.Name != "" {
				name = p.Name
				break
			}
		}
		return tf, name, ok
	}

	name := strings.TrimSpace(fallbackName)
	var playerTf protocol.Transform
	foundPlayer := false
	for _, p := range g.bridge.activeClient().Players() {
		if p.PlayerID == playerID {
			foundPlayer = true
			playerTf = p.Transform
			if p.Name != "" {
				name = p.Name
			}
			break
		}
	}
	if liveTf, ok := g.bridge.activeClient().RemoteTransform(playerID); ok {
		return liveTf, name, true
	}
	if foundPlayer {
		return playerTf, name, true
	}
	return protocol.Transform{}, name, false
}

func (g *botAPIGateway) buildNearbyWorldContextForPlayer(playerID uint32, playerName string, isSelf bool) *botNearbyWorldContext {
	if g.worldSemantics == nil {
		return nil
	}
	selfTf, _ := g.bridge.localTransform()
	yaw := yawFromQuat(selfTf.Rot)

	var speakerPos *([3]float32)
	resolvedName := strings.TrimSpace(playerName)
	if !isSelf && playerID != 0 {
		if tf, foundName, ok := g.lookupPlayerTransformAndName(playerID, resolvedName); ok {
			p := tf.Pos
			speakerPos = &p
			if foundName != "" {
				resolvedName = foundName
			}
		}
	}
	return g.worldSemantics.BuildNearbyContext(selfTf.Pos, yaw, speakerPos, resolvedName, defaultBotNearbyRadiusM)
}

func (g *botAPIGateway) RecordChat(msg protocol.ChatBroadcastData) {
	selfID := g.bridge.activeClient().PlayerID()
	isSelf := selfID != 0 && msg.PlayerID == selfID
	roomID := g.bridge.activeClient().Room().RoomID
	seatIndex := 0
	if isSelf {
		seatIndex = g.bridge.activeClient().SeatIndex()
	} else {
		for _, p := range g.bridge.activeClient().Players() {
			if p.PlayerID == msg.PlayerID {
				seatIndex = p.SeatIndex
				break
			}
		}
	}

	rec := botChatRecord{
		PlayerID:    msg.PlayerID,
		Name:        msg.Name,
		Text:        msg.Text,
		Timestamp:   msg.Timestamp,
		IsSelf:      isSelf,
		RoomID:      roomID,
		SeatIndex:   seatIndex,
		NearbyWorld: g.buildNearbyWorldContextForPlayer(msg.PlayerID, msg.Name, isSelf),
	}
	g.stateMu.Lock()
	g.chats = append(g.chats, rec)
	if len(g.chats) > maxBotChatHistory {
		trim := len(g.chats) - maxBotChatHistory
		g.chats = append([]botChatRecord(nil), g.chats[trim:]...)
	}
	g.stateMu.Unlock()

	g.PublishEvent("chat", "chat", rec)
}

func (g *botAPIGateway) RecordTranscript(tr botVoiceTranscript) {
	if tr.NearbyWorld == nil {
		tr.NearbyWorld = g.buildNearbyWorldContextForPlayer(tr.PlayerID, tr.Name, tr.IsSelf)
	}
	g.stateMu.Lock()
	g.transcripts = append(g.transcripts, tr)
	if len(g.transcripts) > maxBotTranscriptHistory {
		trim := len(g.transcripts) - maxBotTranscriptHistory
		g.transcripts = append([]botVoiceTranscript(nil), g.transcripts[trim:]...)
	}
	g.stateMu.Unlock()

	g.PublishEvent("voice_asr", "voice_transcript", tr)
}

func (g *botAPIGateway) RecordUtterance(meta botUtteranceMeta) {
	if meta.NearbyWorld == nil {
		meta.NearbyWorld = g.buildNearbyWorldContextForPlayer(meta.PlayerID, meta.Name, false)
	}
	g.PublishEvent("voice_utterance", "voice_utterance", meta)
}

func (g *botAPIGateway) RecordPhoto(photo protocol.PlayerPhotoBroadcastData) {
	if g.photoStore == nil {
		return
	}
	jpegBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(photo.ImageB64))
	if err != nil || len(jpegBytes) == 0 || len(jpegBytes) > protocol.MaxPlayerPhotoBytes {
		return
	}

	roomID := g.bridge.activeClient().Room().RoomID
	seatIndex := 0
	for _, p := range g.bridge.activeClient().Players() {
		if p.PlayerID == photo.PlayerID {
			seatIndex = p.SeatIndex
			break
		}
	}

	saved, err := g.photoStore.Save(botPhotoRecord{
		ID:          photo.PhotoID,
		PlayerID:    photo.PlayerID,
		Name:        photo.Name,
		RoomID:      roomID,
		SeatIndex:   seatIndex,
		MimeType:    photo.MimeType,
		Width:       photo.Width,
		Height:      photo.Height,
		Timestamp:   photo.Timestamp,
		Consumed:    false,
		NearbyWorld: g.buildNearbyWorldContextForPlayer(photo.PlayerID, photo.Name, false),
	}, jpegBytes)
	if err != nil {
		return
	}
	g.PublishEvent("photo", "player_photo", saved)
}

func (g *botAPIGateway) PublishVoicePartial(p botVoicePartial) {
	msg := map[string]any{
		"topic":     "voice_asr",
		"type":      "voice_partial",
		"timestamp": time.Now().UnixMilli(),
		"data":      p,
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return
	}
	g.wsMu.Lock()
	for c := range g.wsClients {
		if c.wants("voice_asr") {
			c.sendRaw(raw)
		}
	}
	g.wsMu.Unlock()
}

func (g *botAPIGateway) MarkPlayerSpeaking(playerID uint32) {
	if playerID == 0 {
		return
	}
	g.stateMu.Lock()
	g.speakingUntil[playerID] = time.Now().Add(350 * time.Millisecond)
	g.stateMu.Unlock()
}

func (g *botAPIGateway) PublishVoicePCM(playerID uint32, seq uint32, pcm []byte, rms float64) {
	g.wsMu.Lock()
	clients := make([]*botWSClient, 0, len(g.wsClients))
	for c := range g.wsClients {
		if c.wants("voice_pcm") {
			clients = append(clients, c)
		}
	}
	g.wsMu.Unlock()
	if len(clients) == 0 {
		return
	}
	msg := map[string]any{
		"topic":     "voice_pcm",
		"type":      "voice_pcm",
		"timestamp": time.Now().UnixMilli(),
		"data": map[string]any{
			"playerId":    playerID,
			"seq":         seq,
			"sampleRate":  botVoiceSampleRate,
			"channels":    1,
			"rms":         math.Round(rms*10000) / 10000,
			"pcm16Base64": base64.StdEncoding.EncodeToString(pcm),
		},
	}
	for _, c := range clients {
		c.sendJSON(msg)
	}
}

func (g *botAPIGateway) registerTempVRMA(cleanPath string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		b[0] = byte(time.Now().UnixNano())
	}
	token := hex.EncodeToString(b[:])

	g.vrmaMu.Lock()
	defer g.vrmaMu.Unlock()
	g.vrmaFiles[token] = tempVRMAEntry{
		Token:     token,
		Path:      cleanPath,
		Name:      filepath.Base(cleanPath),
		CreatedAt: time.Now(),
	}
	g.vrmaOrder = append(g.vrmaOrder, token)
	for len(g.vrmaOrder) > maxTempVRMAEntries {
		oldest := g.vrmaOrder[0]
		g.vrmaOrder = g.vrmaOrder[1:]
		delete(g.vrmaFiles, oldest)
	}
	return token
}

func (g *botAPIGateway) lookupTempVRMA(token string) (tempVRMAEntry, bool) {
	g.vrmaMu.Lock()
	defer g.vrmaMu.Unlock()
	ent, ok := g.vrmaFiles[token]
	return ent, ok
}

type feBotSnapshot struct {
	InWorld              bool                 `json:"inWorld"`
	LocalTransform       protocol.Transform   `json:"localTransform"`
	Yaw                  float64              `json:"yaw"`
	Pitch                float64              `json:"pitch"`
	Posture              string               `json:"posture"`
	AnimState            string               `json:"animState"`
	Motion               map[string]any       `json:"motion"`
	HasLocalVRM          bool                 `json:"hasLocalVrm"`
	VRMAPlaying          bool                 `json:"vrmaPlaying"`
	VRMAName             string               `json:"vrmaName"`
	ActiveExpressions    map[string]float64   `json:"activeExpressions"`
	AvailableExpressions []string             `json:"availableExpressions"`
	RemotePlayers        []feRemotePlayerSnap `json:"remotePlayers"`
}

type feRemotePlayerSnap struct {
	PlayerID uint32     `json:"playerId"`
	Name     string     `json:"name"`
	Pos      [3]float32 `json:"pos"`
	Rot      [4]float32 `json:"rot"`
	Speaking bool       `json:"speaking"`
	HasVRM   bool       `json:"hasVrm"`
}

func (g *botAPIGateway) buildStatePayload(ctx context.Context, chatLimit int, includeAssets bool) map[string]any {
	status := g.bridge.botStatusSnapshot()
	connected := g.bridge.activeClient().IsConnected()
	selfID := g.bridge.activeClient().PlayerID()
	selfUUID := g.bridge.activeClient().PlayerUUID()
	room := g.bridge.activeClient().Room()
	seatIdx := g.bridge.activeClient().SeatIndex()
	spawnTf := g.bridge.activeClient().SpawnTransform()

	var fe feBotSnapshot
	feAvailable := false
	if status.RPCConnected {
		rpcCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.get_state", nil)
		cancel()
		if err == nil && len(raw) > 0 {
			if json.Unmarshal(raw, &fe) == nil {
				feAvailable = true
			}
		}
	}

	selfTf, _ := g.bridge.localTransform()
	yaw := 0.0
	pitch := 0.0
	posture := "stand"
	animState := "idle"
	if feAvailable {
		selfTf = fe.LocalTransform
		yaw = fe.Yaw
		pitch = fe.Pitch
		if fe.Posture != "" {
			posture = fe.Posture
		}
		if fe.AnimState != "" {
			animState = fe.AnimState
		}
	} else {
		_ = spawnTf
		yaw = yawFromQuat(selfTf.Rot)
	}

	feRemoteMap := make(map[uint32]feRemotePlayerSnap, len(fe.RemotePlayers))
	for _, r := range fe.RemotePlayers {
		feRemoteMap[r.PlayerID] = r
	}

	rawPlayers := g.bridge.activeClient().Players()
	now := time.Now()
	g.stateMu.RLock()
	speakingMap := make(map[uint32]bool, len(g.speakingUntil))
	for pid, until := range g.speakingUntil {
		if now.Before(until) {
			speakingMap[pid] = true
		}
	}
	chatStart := 0
	if chatLimit > 0 && len(g.chats) > chatLimit {
		chatStart = len(g.chats) - chatLimit
	}
	var recentChat []botChatRecord
	if chatLimit != 0 {
		recentChat = append([]botChatRecord(nil), g.chats[chatStart:]...)
	} else {
		recentChat = []botChatRecord{}
	}
	trLimit := chatLimit
	if trLimit < 0 {
		trLimit = 30
	}
	trStart := 0
	if trLimit > 0 && len(g.transcripts) > trLimit {
		trStart = len(g.transcripts) - trLimit
	}
	var recentTranscripts []botVoiceTranscript
	if chatLimit != 0 {
		recentTranscripts = append([]botVoiceTranscript(nil), g.transcripts[trStart:]...)
	} else {
		recentTranscripts = []botVoiceTranscript{}
	}
	g.stateMu.RUnlock()

	occupiedSeats := make(map[int]bool)
	if seatIdx > 0 {
		occupiedSeats[seatIdx] = true
	}

	fwdX := math.Sin(yaw)
	fwdZ := math.Cos(yaw)
	rightX := -math.Cos(yaw)
	rightZ := math.Sin(yaw)

	playersOut := make([]map[string]any, 0, len(rawPlayers))
	for _, p := range rawPlayers {
		if p.PlayerID == selfID {
			continue
		}
		if p.SeatIndex > 0 {
			occupiedSeats[p.SeatIndex] = true
		}
		pos := p.Transform.Pos
		rot := p.Transform.Rot
		if liveTf, ok := g.bridge.activeClient().RemoteTransform(p.PlayerID); ok {
			pos = liveTf.Pos
			rot = liveTf.Rot
		}
		speaking := speakingMap[p.PlayerID]
		if feR, ok := feRemoteMap[p.PlayerID]; ok {
			pos = feR.Pos
			rot = feR.Rot
			if feR.Speaking {
				speaking = true
			}
		}
		dx := float64(pos[0] - selfTf.Pos[0])
		dz := float64(pos[2] - selfTf.Pos[2])
		dist := math.Sqrt(dx*dx + dz*dz)
		fwdComp := dx*fwdX + dz*fwdZ
		rightComp := dx*rightX + dz*rightZ
		bearingDeg := math.Atan2(rightComp, fwdComp) * 180 / math.Pi

		playersOut = append(playersOut, map[string]any{
			"playerId":   p.PlayerID,
			"uuid":       p.UUID,
			"name":       p.Name,
			"clientType": int(p.ClientType),
			"seatIndex":  p.SeatIndex,
			"isAdmin":    p.IsAdmin,
			"avatarHash": p.AvatarHash,
			"pos":        pos,
			"rot":        rot,
			"distance":   math.Round(dist*1000) / 1000,
			"bearingDeg": math.Round(bearingDeg*10) / 10,
			"speaking":   speaking,
		})
	}
	sort.Slice(playersOut, func(i, j int) bool {
		return playersOut[i]["playerId"].(uint32) < playersOut[j]["playerId"].(uint32)
	})

	maxPlayers := room.MaxPlayers
	if maxPlayers <= 0 {
		maxPlayers = 7
	}
	freeSeats := make([]int, 0, maxPlayers)
	for s := 1; s <= maxPlayers; s++ {
		if !occupiedSeats[s] {
			freeSeats = append(freeSeats, s)
		}
	}

	resp := map[string]any{
		"bot": map[string]any{
			"active":         status.Active,
			"manualTakeover": status.ManualTakeover,
			"listenAddr":     status.EffectiveListenAddr,
			"mcpUrl":         status.MCPURL,
			"rpcConnected":   status.RPCConnected,
			"gatewayId":      g.gatewayID,
			"asr":            status.ASR,
		},
		"connected": connected,
		"self": map[string]any{
			"playerId":          selfID,
			"uuid":              selfUUID,
			"clientType":        int(g.bridge.effectiveClientType()),
			"isAdmin":           g.bridge.activeClient().IsAdmin(),
			"seatIndex":         seatIdx,
			"pos":               selfTf.Pos,
			"rot":               selfTf.Rot,
			"yaw":               math.Round(yaw*10000) / 10000,
			"pitch":             math.Round(pitch*10000) / 10000,
			"posture":           posture,
			"animState":         animState,
			"motion":            fe.Motion,
			"hasLocalVrm":       fe.HasLocalVRM,
			"vrmaPlaying":       fe.VRMAPlaying,
			"vrmaName":          fe.VRMAName,
			"activeExpressions": fe.ActiveExpressions,
		},
		"room": map[string]any{
			"roomId":             room.RoomID,
			"name":               room.Name,
			"layoutType":         room.LayoutType,
			"roundRadius":        protocol.NormalizeRoundRadius(room.RoundRadius),
			"maxPlayers":         maxPlayers,
			"freeSeats":          freeSeats,
			"worldType":          room.WorldType,
			"worldTypeName":      room.WorldType.String(),
			"worldOwnerPlayerId": room.WorldOwnerPlayerID,
			"worldOwnerName":     room.WorldOwnerName,
		},
		"world":             g.worldSemantics.Summary(selfTf.Pos, yaw),
		"players":           playersOut,
		"recentChat":        recentChat,
		"recentTranscripts": recentTranscripts,
		"lastSeq":           g.seqCounter.Load(),
	}

	if includeAssets {
		g.bridge.cfgMu.Lock()
		store := g.bridge.loadStoreLocked()
		models := make([]map[string]any, 0, len(store.Models))
		for _, m := range store.Models {
			models = append(models, map[string]any{
				"id":        m.ID,
				"alias":     m.Alias,
				"fileName":  m.FileName,
				"plainHash": m.PlainHash,
				"available": g.bridge.modelAvailable(m),
			})
		}
		g.bridge.cfgMu.Unlock()

		exprs := fe.AvailableExpressions
		if exprs == nil {
			exprs = []string{}
		}
		resp["assets"] = map[string]any{
			"models":      models,
			"expressions": exprs,
		}
	}
	return resp
}

func (g *botAPIGateway) handleStateGet(w http.ResponseWriter, r *http.Request) {
	chatLimit := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("chatLimit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n < 0 {
				n = 0
			}
			if n > maxBotChatHistory {
				n = maxBotChatHistory
			}
			chatLimit = n
		}
	}
	includeAssets := r.URL.Query().Get("includeAssets") == "true" || r.URL.Query().Get("includeAssets") == "1"
	writeBridgeJSON(w, http.StatusOK, g.buildStatePayload(r.Context(), chatLimit, includeAssets))
}

type botWorldSemanticsRequest struct {
	Origin            string     `json:"origin"`
	PlayerID          uint32     `json:"playerId"`
	Point             [3]float32 `json:"point"`
	HasPoint          bool       `json:"hasPoint"`
	Radius            float64    `json:"radius"`
	Semantics         []string   `json:"semantics"`
	IncludeStructural bool       `json:"includeStructural"`
	MaxObjects        int        `json:"maxObjects"`
}

func (g *botAPIGateway) resolveBotPoseForQuery(ctx context.Context) (protocol.Transform, float64) {
	status := g.bridge.botStatusSnapshot()
	if status.RPCConnected {
		rpcCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.get_state", nil)
		cancel()
		if err == nil && len(raw) > 0 {
			var fe feBotSnapshot
			if json.Unmarshal(raw, &fe) == nil {
				return fe.LocalTransform, fe.Yaw
			}
		}
	}
	selfTf, _ := g.bridge.localTransform()
	return selfTf, yawFromQuat(selfTf.Rot)
}

func (g *botAPIGateway) queryWorldSemantics(ctx context.Context, req botWorldSemanticsRequest) (botWorldSemanticsResult, error) {
	if g.worldSemantics == nil {
		return botWorldSemanticsResult{}, errors.New("world semantic index unavailable")
	}

	origin := strings.ToLower(strings.TrimSpace(req.Origin))
	if origin == "" {
		origin = "self"
	}

	q := botWorldSemanticsQuery{
		Origin:            origin,
		Radius:            req.Radius,
		Semantics:         req.Semantics,
		IncludeStructural: req.IncludeStructural,
		MaxObjects:        req.MaxObjects,
	}

	switch origin {
	case "self":
		selfTf, yaw := g.resolveBotPoseForQuery(ctx)
		q.RefPos = selfTf.Pos
		q.RefYaw = yaw
		q.HasYaw = true
		q.RefPlayerID = g.bridge.activeClient().PlayerID()
	case "player":
		if req.PlayerID == 0 {
			return botWorldSemanticsResult{}, errors.New("origin='player' requires playerId >= 1")
		}
		tf, name, ok := g.lookupPlayerTransformAndName(req.PlayerID, "")
		if !ok {
			return botWorldSemanticsResult{}, fmt.Errorf("player %d not found in current room", req.PlayerID)
		}
		q.RefPos = tf.Pos
		q.RefYaw = yawFromQuat(tf.Rot)
		q.HasYaw = true
		q.RefPlayerID = req.PlayerID
		q.RefPlayerName = name
	case "point":
		if !req.HasPoint {
			return botWorldSemanticsResult{}, errors.New("origin='point' requires point=[x, y, z]")
		}
		q.RefPos = req.Point
	case "room":
		// Room-wide sorted by area descending; radius filter disabled unless explicit.
	default:
		return botWorldSemanticsResult{}, fmt.Errorf("invalid origin %q: use 'self', 'player', 'room', or 'point'", req.Origin)
	}

	return g.worldSemantics.Query(q), nil
}

func (g *botAPIGateway) handleWorldSemanticsGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := botWorldSemanticsRequest{
		Origin:            q.Get("origin"),
		IncludeStructural: true,
	}
	if rawPID := strings.TrimSpace(q.Get("playerId")); rawPID != "" {
		pid, err := strconv.ParseUint(rawPID, 10, 32)
		if err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid playerId"})
			return
		}
		req.PlayerID = uint32(pid)
	}
	if rawPt := strings.TrimSpace(q.Get("point")); rawPt != "" {
		parts := strings.Split(rawPt, ",")
		if len(parts) != 3 {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid point: expected x,y,z"})
			return
		}
		for i, part := range parts {
			v, err := strconv.ParseFloat(strings.TrimSpace(part), 32)
			if err != nil {
				writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid point coordinate"})
				return
			}
			req.Point[i] = float32(v)
		}
		req.HasPoint = true
	}
	if rawRad := strings.TrimSpace(q.Get("radius")); rawRad != "" {
		rad, err := strconv.ParseFloat(rawRad, 64)
		if err != nil || rad < 0 {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid radius"})
			return
		}
		req.Radius = rad
	}
	if rawSem := strings.TrimSpace(q.Get("semantics")); rawSem != "" {
		req.Semantics = strings.Split(rawSem, ",")
	}
	if rawStruct := strings.TrimSpace(q.Get("includeStructural")); rawStruct != "" {
		req.IncludeStructural = parseQueryBool(rawStruct)
	}
	if rawMax := strings.TrimSpace(q.Get("maxObjects")); rawMax != "" {
		n, err := strconv.Atoi(rawMax)
		if err != nil || n <= 0 {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid maxObjects"})
			return
		}
		req.MaxObjects = n
	}

	res, err := g.queryWorldSemantics(r.Context(), req)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, res)
}

func (g *botAPIGateway) pollEventsFiltered(sinceSeq uint64, limit int, topics map[string]bool, allTopics bool, excludeSelf bool) ([]botEvent, uint64, bool, bool) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	g.stateMu.RLock()
	matched := make([]botEvent, 0, limit)
	hasMore := false
	truncated := sinceSeq > 0 && len(g.events) > 0 && g.events[0].Seq > sinceSeq+1
	for _, ev := range g.events {
		if ev.Seq <= sinceSeq {
			continue
		}
		if !allTopics && len(topics) > 0 && !topics[strings.ToLower(ev.Topic)] {
			continue
		}
		if excludeSelf && botEventIsSelf(ev) {
			continue
		}
		if len(matched) >= limit {
			hasMore = true
			break
		}
		matched = append(matched, ev)
	}
	lastSeq := g.seqCounter.Load()
	g.stateMu.RUnlock()

	if hasMore && len(matched) > 0 {
		lastSeq = matched[len(matched)-1].Seq
	}
	return matched, lastSeq, hasMore, truncated
}

func (g *botAPIGateway) pollEvents(sinceSeq uint64, limit int) ([]botEvent, uint64, bool) {
	matched, lastSeq, hasMore, _ := g.pollEventsFiltered(sinceSeq, limit, nil, true, false)
	return matched, lastSeq, hasMore
}

func (g *botAPIGateway) handleEventsGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var sinceSeq uint64
	if raw := strings.TrimSpace(q.Get("sinceSeq")); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid sinceSeq"})
			return
		}
		sinceSeq = n
	}
	limit := 50
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}

	var topics map[string]bool
	allTopics := true
	if rawTopics := strings.TrimSpace(q.Get("topics")); rawTopics != "" {
		topics, allTopics = parseTopicFilter(strings.Split(rawTopics, ","))
		if !allTopics && len(topics) == 0 {
			allTopics = true
		}
	}
	excludeSelf := parseQueryBool(q.Get("excludeSelf"))

	matched, lastSeq, hasMore, truncated := g.pollEventsFiltered(sinceSeq, limit, topics, allTopics, excludeSelf)
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"events":    matched,
		"lastSeq":   lastSeq,
		"hasMore":   hasMore,
		"truncated": truncated,
		"gatewayId": g.gatewayID,
	})
}

func (g *botAPIGateway) handleSessionPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action     string  `json:"action"`
		ServerAddr string  `json:"serverAddr"`
		Password   string  `json:"password"`
		RoomID     *uint32 `json:"roomId"`
	}
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "connect":
		addr := strings.TrimSpace(req.ServerAddr)
		if addr == "" {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "serverAddr is required for connect"})
			return
		}
		rpcCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		params := map[string]any{
			"serverAddr": addr,
			"password":   req.Password,
		}
		if req.RoomID != nil {
			params["roomId"] = *req.RoomID
		}
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "session.connect", params)
		if err != nil {
			writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		var out any
		_ = json.Unmarshal(raw, &out)
		writeBridgeJSON(w, http.StatusOK, out)

	case "disconnect":
		if g.bridge.botStatusSnapshot().RPCConnected {
			rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			raw, err := g.bridge.CallFrontendRPC(rpcCtx, "session.disconnect", nil)
			cancel()
			if err == nil {
				var out any
				_ = json.Unmarshal(raw, &out)
				writeBridgeJSON(w, http.StatusOK, out)
				return
			}
		}
		g.bridge.activeClient().Disconnect()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"disconnected": true})

	case "switch_room":
		if !g.bridge.activeClient().IsConnected() {
			writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": "not connected; call action=connect first"})
			return
		}
		if req.RoomID == nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "roomId is required for switch_room"})
			return
		}
		if err := g.bridge.activeClient().SwitchRoom(*req.RoomID); err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "roomId": *req.RoomID})

	default:
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "action must be one of connect, disconnect, switch_room"})
	}
}

func (g *botAPIGateway) handleSeatPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action    string `json:"action"`
		SeatIndex int    `json:"seatIndex"`
	}
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if !g.bridge.activeClient().IsConnected() {
		writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": "not connected; call /api/v1/bot/session first"})
		return
	}

	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "select":
		room := g.bridge.activeClient().Room()
		maxSeats := room.MaxPlayers
		if maxSeats <= 0 {
			maxSeats = 7
		}
		if req.SeatIndex < 1 || req.SeatIndex > maxSeats {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{
				"error": fmt.Sprintf("seatIndex must be between 1 and %d", maxSeats),
			})
			return
		}
		occupied := make(map[int]uint32)
		selfID := g.bridge.activeClient().PlayerID()
		for _, p := range g.bridge.activeClient().Players() {
			if p.PlayerID != selfID && p.SeatIndex > 0 {
				occupied[p.SeatIndex] = p.PlayerID
			}
		}
		if occupantID, taken := occupied[req.SeatIndex]; taken {
			freeSeats := make([]int, 0, maxSeats)
			selfSeat := g.bridge.activeClient().SeatIndex()
			for s := 1; s <= maxSeats; s++ {
				if occupied[s] == 0 && s != selfSeat {
					freeSeats = append(freeSeats, s)
				}
			}
			writeBridgeJSON(w, http.StatusConflict, map[string]any{
				"error":     fmt.Sprintf("seat #%d is occupied by player #%d", req.SeatIndex, occupantID),
				"freeSeats": freeSeats,
			})
			return
		}
		if err := g.bridge.activeClient().SelectSeat(req.SeatIndex); err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "seatIndex": req.SeatIndex})

	case "reset":
		rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.seat.reset", nil)
		if err != nil {
			writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		var out any
		_ = json.Unmarshal(raw, &out)
		writeBridgeJSON(w, http.StatusOK, out)

	default:
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "action must be select or reset"})
	}
}

func (g *botAPIGateway) applyBotAvatar(ctx context.Context, modelIDRaw, filePathRaw string) (map[string]any, int, error) {
	modelID := protocol.NormalizeUUID(modelIDRaw)
	filePath := strings.TrimSpace(filePathRaw)
	if modelID == "" && filePath == "" {
		return nil, http.StatusBadRequest, errors.New("either modelId or filePath is required")
	}

	var (
		data      []byte
		fileName  string
		plainHash string
		alias     string
	)

	if modelID != "" {
		g.bridge.cfgMu.Lock()
		store := g.bridge.loadStoreLocked()
		idx := store.FindModelIndex(modelID)
		if idx < 0 {
			g.bridge.cfgMu.Unlock()
			return nil, http.StatusNotFound, errors.New("modelId not found in client library")
		}
		m := store.Models[idx]
		bytesRead, foundName, err := g.bridge.readModelBytes(store, m.ID, m.PlainHash)
		if err != nil {
			g.bridge.cfgMu.Unlock()
			return nil, http.StatusNotFound, errors.New("saved model file is missing or unreadable")
		}
		data = bytesRead
		fileName = m.FileName
		if fileName == "" {
			fileName = foundName
		}
		plainHash = m.PlainHash
		alias = m.Alias
		if profIdx := store.FindIndex(g.bridge.activeUUID); profIdx >= 0 {
			p := store.Profiles[profIdx]
			p.AvatarModelID = m.ID
			p.AvatarPlainHash = m.PlainHash
			p.AvatarFileName = fileName
			store.UpsertProfile(p)
			_ = clientcore.SaveProfileStore(g.bridge.configPath, store)
		}
		g.bridge.cfgMu.Unlock()
	} else {
		cleanPath, info, err := validateBotLocalFile(filePath, []string{".vrm"}, maxBotVRMFileSize)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		bytesRead, err := os.ReadFile(cleanPath)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		data = bytesRead
		fileName = filepath.Base(cleanPath)
		plainHash = clientcore.ComputeSHA256(data)
		alias = clientcore.DefaultModelAlias(fileName)

		if cache := g.bridge.activeClient().AvatarCache(); cache != nil {
			cache.RegisterExternalPath(plainHash, cleanPath)
		}
		g.bridge.cfgMu.Lock()
		store := g.bridge.loadStoreLocked()
		saved := store.UpsertModel(clientcore.SavedModel{
			Alias:      alias,
			FileName:   fileName,
			SourcePath: cleanPath,
			PlainHash:  plainHash,
			FileSize:   info.Size(),
		})
		modelID = saved.ID
		if profIdx := store.FindIndex(g.bridge.activeUUID); profIdx >= 0 {
			p := store.Profiles[profIdx]
			p.AvatarModelID = saved.ID
			p.AvatarPlainHash = plainHash
			p.AvatarFileName = fileName
			store.UpsertProfile(p)
		}
		_ = clientcore.SaveProfileStore(g.bridge.configPath, store)
		g.bridge.cfgMu.Unlock()
	}

	var hash string
	var uploaded bool
	if g.bridge.activeClient().IsConnected() {
		upHash, upFlag, err := g.bridge.activeClient().UploadAndAnnounceAvatar(ctx, data, fileName)
		if err != nil {
			return nil, http.StatusBadGateway, err
		}
		hash = upHash
		uploaded = upFlag
	}

	var rpcResult any
	if g.bridge.botStatusSnapshot().RPCConnected && g.bridge.activeClient().IsConnected() {
		rpcCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.avatar.load", map[string]any{
			"plainHash": plainHash,
			"fileName":  fileName,
			"modelId":   modelID,
			"alias":     alias,
		})
		cancel()
		if err != nil {
			return nil, http.StatusBadGateway, err
		}
		_ = json.Unmarshal(raw, &rpcResult)
	}

	return map[string]any{
		"ok":        true,
		"modelId":   modelID,
		"alias":     alias,
		"fileName":  fileName,
		"plainHash": plainHash,
		"hash":      hash,
		"uploaded":  uploaded,
		"frontend":  rpcResult,
	}, http.StatusOK, nil
}

func (g *botAPIGateway) handleAvatarPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ModelID  string `json:"modelId"`
		FilePath string `json:"filePath"`
	}
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	res, status, err := g.applyBotAvatar(r.Context(), req.ModelID, req.FilePath)
	if err != nil {
		writeBridgeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, status, res)
}

func (g *botAPIGateway) handleMotionMovePost(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	mode, _ := req["mode"].(string)
	switch mode {
	case "move_to", "follow", "look_at", "stop":
	default:
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "mode must be move_to, follow, look_at, or stop"})
		return
	}

	rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.motion.move", req)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	var out any
	_ = json.Unmarshal(raw, &out)
	writeBridgeJSON(w, http.StatusOK, out)
}

func (g *botAPIGateway) handleMotionActionPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Posture string `json:"posture"`
		Jump    bool   `json:"jump"`
	}
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if req.Posture != "" && req.Posture != "stand" && req.Posture != "crouch" && req.Posture != "prone" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "posture must be stand, crouch, or prone"})
		return
	}

	rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.motion.action", req)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	var out any
	_ = json.Unmarshal(raw, &out)
	writeBridgeJSON(w, http.StatusOK, out)
}

func (g *botAPIGateway) handleExpressionPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Blends     map[string]float64 `json:"blends"`
		DurationMs float64            `json:"durationMs"`
		FadeMs     *float64           `json:"fadeMs"`
	}
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if req.Blends == nil {
		req.Blends = map[string]float64{}
	}
	fadeMs := 250.0
	if req.FadeMs != nil {
		fadeMs = *req.FadeMs
	}
	if fadeMs < 0 {
		fadeMs = 0
	} else if fadeMs > 5000 {
		fadeMs = 5000
	}

	rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.expression.set", map[string]any{
		"blends":     req.Blends,
		"durationMs": req.DurationMs,
		"fadeMs":     fadeMs,
	})
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	var out any
	_ = json.Unmarshal(raw, &out)
	writeBridgeJSON(w, http.StatusOK, out)
}

func (g *botAPIGateway) handleVrmaPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action   string `json:"action"`
		FilePath string `json:"filePath"`
		Loop     *bool  `json:"loop"`
	}
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "play"
	}
	switch action {
	case "stop":
		rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.vrma", map[string]any{"action": "stop"})
		if err != nil {
			writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		var out any
		_ = json.Unmarshal(raw, &out)
		writeBridgeJSON(w, http.StatusOK, out)

	case "play":
		cleanPath, _, err := validateBotLocalFile(req.FilePath, []string{".vrma"}, maxBotVRMAFileSize)
		if err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		token := g.registerTempVRMA(cleanPath)
		loop := true
		if req.Loop != nil {
			loop = *req.Loop
		}
		rpcCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.vrma", map[string]any{
			"action": "play",
			"token":  token,
			"name":   filepath.Base(cleanPath),
			"loop":   loop,
		})
		if err != nil {
			writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		var out any
		_ = json.Unmarshal(raw, &out)
		writeBridgeJSON(w, http.StatusOK, out)

	default:
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "action must be play or stop"})
	}
}

func (g *botAPIGateway) handleChatPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "text is required"})
		return
	}
	if utf8.RuneCountInString(text) > 500 {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "text exceeds 500 characters limit"})
		return
	}
	if !g.bridge.activeClient().IsConnected() {
		writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": "not connected to server"})
		return
	}
	if err := g.bridge.activeClient().SendChat(text); err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	g.clearThinkingIfActive()
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "text": text})
}

func (g *botAPIGateway) clearThinkingIfActive() {
	if !g.thinkingActive.Swap(false) {
		return
	}
	if g.bridge != nil && g.bridge.activeClient() != nil && g.bridge.activeClient().IsConnected() {
		_ = g.bridge.activeClient().SendPlayerStatus("", "", 0)
	}
}

func (g *botAPIGateway) handleStatusPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Thinking *bool  `json:"thinking"`
		Status   string `json:"status"`
		Text     string `json:"text"`
		TTLMs    int64  `json:"ttlMs"`
	}
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	rawStatus := strings.ToLower(strings.TrimSpace(req.Status))
	if rawStatus == "" && req.Thinking != nil {
		if *req.Thinking {
			rawStatus = protocol.PlayerStatusThinking
		}
	} else if rawStatus != "" && rawStatus != protocol.PlayerStatusThinking {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "status must be 'thinking' or empty"})
		return
	}

	text := strings.TrimSpace(req.Text)
	var ttlMs int64
	if rawStatus == protocol.PlayerStatusThinking {
		if text == "" {
			text = "思考中"
		}
		ttlMs = req.TTLMs
		if ttlMs <= 0 {
			ttlMs = protocol.DefaultPlayerStatusTTLMs
		} else if ttlMs < protocol.MinPlayerStatusTTLMs {
			ttlMs = protocol.MinPlayerStatusTTLMs
		} else if ttlMs > protocol.MaxPlayerStatusTTLMs {
			ttlMs = protocol.MaxPlayerStatusTTLMs
		}
	} else {
		text = ""
	}

	if !g.bridge.activeClient().IsConnected() {
		writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": "not connected to server"})
		return
	}
	if err := g.bridge.activeClient().SendPlayerStatus(rawStatus, text, ttlMs); err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	isThinking := rawStatus == protocol.PlayerStatusThinking
	g.thinkingActive.Store(isThinking)
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"status":   rawStatus,
		"thinking": isThinking,
		"text":     text,
		"ttlMs":    ttlMs,
	})
}

func (g *botAPIGateway) handleVoiceUtterancesGet(w http.ResponseWriter, r *http.Request) {
	if g.bridge.botAudio == nil {
		writeBridgeJSON(w, http.StatusOK, map[string]any{"utterances": []any{}})
		return
	}
	list := g.bridge.botAudio.ListUtterances()
	writeBridgeJSON(w, http.StatusOK, map[string]any{"utterances": list})
}

func (g *botAPIGateway) handleVoiceUtteranceDownload(w http.ResponseWriter, r *http.Request) {
	if g.bridge.botAudio == nil {
		http.Error(w, "audio pipeline unavailable", http.StatusNotFound)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	wav, ok := g.bridge.botAudio.GetUtteranceWAV(id)
	if !ok {
		http.Error(w, "utterance not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
	_, _ = w.Write(wav)
}

func (g *botAPIGateway) handlePhotosGet(w http.ResponseWriter, r *http.Request) {
	if g.photoStore == nil {
		writeBridgeJSON(w, http.StatusOK, map[string]any{"photos": []any{}})
		return
	}
	q := r.URL.Query()
	unconsumedOnly := parseQueryBool(q.Get("unconsumed"))
	includeBase64 := parseQueryBool(q.Get("includeBase64"))

	var roomIDPtr *uint32
	if rawRoom := strings.TrimSpace(q.Get("roomId")); rawRoom != "" {
		v, err := strconv.ParseUint(rawRoom, 10, 32)
		if err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid roomId"})
			return
		}
		rid := uint32(v)
		roomIDPtr = &rid
	}
	limit := 20
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
			limit = n
		}
	}

	records := g.photoStore.List(unconsumedOnly, roomIDPtr, limit)
	if !includeBase64 {
		writeBridgeJSON(w, http.StatusOK, map[string]any{"photos": records})
		return
	}
	enriched := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		rawBytes, _ := json.Marshal(rec)
		var m map[string]any
		if json.Unmarshal(rawBytes, &m) != nil {
			continue
		}
		if _, data, ok := g.photoStore.Get(rec.ID); ok {
			m["imageBase64"] = base64.StdEncoding.EncodeToString(data)
		}
		enriched = append(enriched, m)
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"photos": enriched})
}

func (g *botAPIGateway) handlePhotoDownload(w http.ResponseWriter, r *http.Request) {
	if g.photoStore == nil {
		http.Error(w, "photo store unavailable", http.StatusNotFound)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	rec, data, ok := g.photoStore.Get(id)
	if !ok {
		http.Error(w, "photo not found", http.StatusNotFound)
		return
	}
	mimeType := strings.TrimSpace(rec.MimeType)
	if mimeType == "" {
		mimeType = "image/jpeg"
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (g *botAPIGateway) handlePhotosAckPost(w http.ResponseWriter, r *http.Request) {
	if g.photoStore == nil {
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "acked": 0})
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	acked := g.photoStore.Ack(req.IDs)
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "acked": acked})
}

func (g *botAPIGateway) handleVoiceSpeakPost(w http.ResponseWriter, r *http.Request) {
	if g.bridge.botAudio == nil {
		writeBridgeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "audio pipeline unavailable"})
		return
	}
	if !g.bridge.activeClient().IsConnected() {
		writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": "not connected; call /api/v1/bot/session first"})
		return
	}
	var req struct {
		WavPath     string `json:"wavPath"`
		WavBase64   string `json:"wavBase64"`
		Pcm16Base64 string `json:"pcm16Base64"`
		Interrupt   bool   `json:"interrupt"`
	}
	// Limit base64 JSON payload (~28 MB allows 20 MB WAV after base64 overhead)
	if err := json.NewDecoder(io.LimitReader(r.Body, 28<<20)).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	var (
		pcm16 []byte
		err   error
	)
	switch {
	case strings.TrimSpace(req.WavPath) != "":
		cleanPath, _, vErr := validateBotLocalFile(req.WavPath, []string{".wav"}, maxBotWAVFileSize)
		if vErr != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": vErr.Error()})
			return
		}
		wavBytes, rErr := os.ReadFile(cleanPath)
		if rErr != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": rErr.Error()})
			return
		}
		pcm16, err = decodeWAVToPCM16Mono16k(wavBytes)
	case strings.TrimSpace(req.WavBase64) != "":
		wavBytes, dErr := base64.StdEncoding.DecodeString(strings.TrimSpace(req.WavBase64))
		if dErr != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid wavBase64"})
			return
		}
		if len(wavBytes) > maxBotWAVFileSize {
			writeBridgeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "wavBase64 exceeds 20 MB limit"})
			return
		}
		pcm16, err = decodeWAVToPCM16Mono16k(wavBytes)
	case strings.TrimSpace(req.Pcm16Base64) != "":
		pcm16, err = base64.StdEncoding.DecodeString(strings.TrimSpace(req.Pcm16Base64))
		if err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid pcm16Base64"})
			return
		}
		if len(pcm16) > maxBotWAVFileSize {
			writeBridgeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "pcm16Base64 exceeds 20 MB limit"})
			return
		}
	default:
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "one of wavPath, wavBase64, or pcm16Base64 is required"})
		return
	}

	if err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	durationMs, frames, qLen := g.bridge.botAudio.EnqueuePCM16(pcm16, req.Interrupt)
	g.clearThinkingIfActive()
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"durationMs": durationMs,
		"frames":     frames,
		"queueLen":   qLen,
		"interrupt":  req.Interrupt,
	})
}

func (g *botAPIGateway) handleVoiceStopPost(w http.ResponseWriter, r *http.Request) {
	if g.bridge.botAudio != nil {
		g.bridge.botAudio.StopSpeaking()
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "stopped": true})
}

type botVisionOptions struct {
	Mode     string
	PlayerID uint32
	Width    int
	Height   int
	Quality  float64
	FOV      float64
}

type botVisionResult struct {
	MimeType       string           `json:"mimeType"`
	Width          int              `json:"width"`
	Height         int              `json:"height"`
	Mode           string           `json:"mode"`
	ImageBase64    string           `json:"imageBase64"`
	CameraPos      [3]float64       `json:"cameraPos"`
	CameraTarget   [3]float64       `json:"cameraTarget"`
	VisiblePlayers []map[string]any `json:"visiblePlayers"`
	CapturedAt     int64            `json:"capturedAt"`
}

func (g *botAPIGateway) captureVision(ctx context.Context, opts botVisionOptions) (*botVisionResult, int, error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "first_person"
	}
	switch mode {
	case "first_person", "look_at", "overview":
	default:
		return nil, http.StatusBadRequest, errors.New("mode must be first_person, look_at, or overview")
	}
	if mode == "look_at" && opts.PlayerID == 0 {
		return nil, http.StatusBadRequest, errors.New("playerId is required when mode=look_at")
	}

	width := opts.Width
	if width <= 0 {
		width = 640
	} else if width < 160 {
		width = 160
	} else if width > 1280 {
		width = 1280
	}

	height := opts.Height
	if height <= 0 {
		height = 360
	} else if height < 120 {
		height = 120
	} else if height > 720 {
		height = 720
	}

	quality := opts.Quality
	if quality <= 0 {
		quality = 0.78
	} else if quality < 0.3 {
		quality = 0.3
	} else if quality > 0.95 {
		quality = 0.95
	}

	params := map[string]any{
		"mode":    mode,
		"width":   width,
		"height":  height,
		"quality": quality,
	}
	if opts.PlayerID > 0 {
		params["playerId"] = opts.PlayerID
	}
	if opts.FOV > 0 {
		params["fov"] = opts.FOV
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.vision.capture", params)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(rpcCtx.Err(), context.DeadlineExceeded) {
			return nil, http.StatusGatewayTimeout, errors.New("vision capture timed out (3s): keep desktop window un-minimized")
		}
		return nil, http.StatusBadGateway, err
	}

	var res botVisionResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("invalid vision capture payload: %w", err)
	}
	if res.VisiblePlayers == nil {
		res.VisiblePlayers = []map[string]any{}
	}
	return &res, http.StatusOK, nil
}

func (g *botAPIGateway) handleVisionGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var playerID uint32
	if raw := strings.TrimSpace(q.Get("playerId")); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || n == 0 {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid playerId"})
			return
		}
		playerID = uint32(n)
	}
	width, _ := strconv.Atoi(strings.TrimSpace(q.Get("width")))
	height, _ := strconv.Atoi(strings.TrimSpace(q.Get("height")))
	quality, _ := strconv.ParseFloat(strings.TrimSpace(q.Get("quality")), 64)

	res, code, err := g.captureVision(r.Context(), botVisionOptions{
		Mode:     q.Get("mode"),
		PlayerID: playerID,
		Width:    width,
		Height:   height,
		Quality:  quality,
	})
	if err != nil {
		writeBridgeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}

	if strings.EqualFold(strings.TrimSpace(q.Get("format")), "json") {
		writeBridgeJSON(w, http.StatusOK, res)
		return
	}

	jpegBytes, err := base64.StdEncoding.DecodeString(res.ImageBase64)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed decoding captured jpeg"})
		return
	}
	visJSON, _ := json.Marshal(res.VisiblePlayers)
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(jpegBytes)))
	w.Header().Set("X-Vision-Mode", res.Mode)
	w.Header().Set("X-Vision-Width", strconv.Itoa(res.Width))
	w.Header().Set("X-Vision-Height", strconv.Itoa(res.Height))
	w.Header().Set("X-Vision-Visible-Players", string(visJSON))
	_, _ = w.Write(jpegBytes)
}

func (g *botAPIGateway) handleBotWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var (
		sinceSeq    uint64
		hasSinceSeq bool
	)
	if rawSince := strings.TrimSpace(q.Get("sinceSeq")); rawSince != "" {
		n, err := strconv.ParseUint(rawSince, 10, 64)
		if err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid sinceSeq"})
			return
		}
		sinceSeq = n
		hasSinceSeq = true
	}
	excludeSelf := parseQueryBool(q.Get("excludeSelf"))
	clientGatewayID := strings.TrimSpace(q.Get("gatewayId"))
	rawTopics := strings.Split(q.Get("topics"), ",")

	// Strict default origin policy (no InsecureSkipVerify) blocks cross-origin browser hijacking
	// while still permitting direct loopback CLI/Python/Agent clients without an Origin header.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}

	client := newBotWSClient(conn, rawTopics, excludeSelf)

	selfID := g.bridge.activeClient().PlayerID()
	roomID := g.bridge.activeClient().Room().RoomID
	connected := g.bridge.activeClient().IsConnected()

	g.stateMu.RLock()
	g.wsMu.Lock()
	currentLastSeq := g.seqCounter.Load()
	var (
		replayed  []botEvent
		truncated bool
		seqReset  bool
	)
	if hasSinceSeq {
		if (clientGatewayID != "" && clientGatewayID != g.gatewayID) || sinceSeq > currentLastSeq {
			seqReset = true
			sinceSeq = 0
			truncated = len(g.events) > 0 && g.events[0].Seq > 1
		} else {
			truncated = sinceSeq > 0 && len(g.events) > 0 && g.events[0].Seq > sinceSeq+1
		}
		for _, ev := range g.events {
			if ev.Seq > sinceSeq && client.wantsEvent(ev) {
				replayed = append(replayed, ev)
			}
		}
	}
	client.sendJSON(map[string]any{
		"topic":     "lifecycle",
		"type":      "hello",
		"timestamp": time.Now().UnixMilli(),
		"data": map[string]any{
			"gatewayId":    g.gatewayID,
			"seqReset":     seqReset,
			"selfPlayerId": selfID,
			"roomId":       roomID,
			"connected":    connected,
			"lastSeq":      currentLastSeq,
			"replayed":     len(replayed),
			"truncated":    truncated,
			"excludeSelf":  excludeSelf,
			"topics":       client.topicList(),
		},
	})
	for _, ev := range replayed {
		client.sendJSON(ev)
	}
	g.wsClients[client] = struct{}{}
	g.wsMu.Unlock()
	g.stateMu.RUnlock()

	defer func() {
		g.wsMu.Lock()
		delete(g.wsClients, client)
		g.wsMu.Unlock()
		client.close()
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go client.writeLoop(ctx)

	if client.wants("state") {
		go func() {
			ticker := time.NewTicker(500 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-client.done:
					return
				case <-ticker.C:
					client.sendJSON(map[string]any{
						"topic":     "state",
						"type":      "state",
						"timestamp": time.Now().UnixMilli(),
						"data":      g.buildStatePayload(ctx, 0, false),
					})
				}
			}
		}()
	}

	for {
		mt, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if mt == websocket.MessageBinary {
			if isValidVMCPacket(data) {
				g.bridge.forwardExternalVMC(data)
			}
			continue
		}
		if mt == websocket.MessageText {
			var msg struct {
				Type        string         `json:"type"`
				MoveX       *float64       `json:"moveX"`
				MoveZ       *float64       `json:"moveZ"`
				Yaw         *float64       `json:"yaw"`
				Pitch       *float64       `json:"pitch"`
				Sprint      bool           `json:"sprint"`
				TTLMs       *float64       `json:"ttlMs"`
				Pcm16Base64 string         `json:"pcm16Base64"`
				Interrupt   bool           `json:"interrupt"`
				Data        map[string]any `json:"data"`
			}
			if json.Unmarshal(data, &msg) != nil {
				continue
			}
			switch msg.Type {
			case "ping":
				client.sendJSON(map[string]any{"type": "pong", "timestamp": time.Now().UnixMilli()})
			case "move_input":
				payload := map[string]any{"sprint": msg.Sprint}
				if msg.Data != nil {
					payload = msg.Data
				} else {
					if msg.MoveX != nil {
						payload["moveX"] = *msg.MoveX
					}
					if msg.MoveZ != nil {
						payload["moveZ"] = *msg.MoveZ
					}
					if msg.Yaw != nil {
						payload["yaw"] = *msg.Yaw
					}
					if msg.Pitch != nil {
						payload["pitch"] = *msg.Pitch
					}
					if msg.TTLMs != nil {
						payload["ttlMs"] = *msg.TTLMs
					}
				}
				g.bridge.emitEvent("bot_move_input", payload)
			case "voice_pcm":
				if g.bridge.botAudio != nil && g.bridge.activeClient().IsConnected() {
					b64 := msg.Pcm16Base64
					interrupt := msg.Interrupt
					if b64 == "" && msg.Data != nil {
						b64, _ = msg.Data["pcm16Base64"].(string)
						if intr, ok := msg.Data["interrupt"].(bool); ok {
							interrupt = intr
						}
					}
					if b64 != "" {
						if pcm, dErr := base64.StdEncoding.DecodeString(b64); dErr == nil && len(pcm) > 0 && len(pcm) <= maxBotWAVFileSize {
							g.bridge.botAudio.EnqueuePCM16(pcm, interrupt)
						}
					}
				}
			}
		}
	}
}

func decodeJSONBody(body io.Reader, dst any) error {
	return json.NewDecoder(io.LimitReader(body, 2<<20)).Decode(dst)
}
