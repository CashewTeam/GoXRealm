package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/protocol"
)

func (m *multiServerManager) RefreshServerWorlds(ctx context.Context, serverID string) ([]protocol.WorldInfo, error) {
	m.mu.RLock()
	mc := m.conns[serverID]
	if mc == nil {
		m.mu.RUnlock()
		return nil, errors.New("server not found")
	}
	cl := mc.client
	connected := cl != nil && cl.IsConnected()
	m.mu.RUnlock()

	if !connected {
		return nil, errors.New("server not connected")
	}
	worlds, err := cl.FetchWorlds(ctx)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if mc2 := m.conns[serverID]; mc2 != nil {
		mc2.worlds = worlds
	}
	m.mu.Unlock()

	m.bridge.emitEvent("server_worlds_updated", map[string]any{
		"serverId": serverID,
		"worlds":   worlds,
	})
	m.emitConnectionsUpdated()
	return worlds, nil
}

func (b *localBridge) emitUploadProgress(serverID, stage, filePath string, sent, total, speed int64) {
	if b == nil {
		return
	}
	pct := 0.0
	if total > 0 {
		pct = float64(sent) / float64(total)
		if pct > 1 {
			pct = 1
		}
	}
	event := "world_upload_progress"
	if stage == "avatar" {
		event = "avatar_upload_progress"
	}
	b.emitEvent(event, map[string]any{
		"bytesPerSecond": speed,
		"serverId":       serverID,
		"stage":          stage,
		"fileName":       filepath.Base(strings.TrimSpace(filePath)),
		"sentBytes":      sent,
		"totalBytes":     total,
		"progress":       pct,
	})
}

func (m *multiServerManager) CreateServerWorld(ctx context.Context, serverID string, req LocalWorldUpsertRequest) (protocol.WorldInfo, []protocol.WorldInfo, error) {
	if err := moderation.Validate(moderation.World, req.Name); err != nil {
		return protocol.WorldInfo{}, nil, err
	}
	if serverID == embeddedServerConnID {
		if m.bridge == nil || m.bridge.embedded == nil {
			return protocol.WorldInfo{}, nil, errors.New("本地内置服务器不可用")
		}
		snap, err := m.bridge.embedded.CreateLocalWorld(req)
		if err != nil {
			return protocol.WorldInfo{}, nil, err
		}
		worlds, _ := m.RefreshServerWorlds(ctx, serverID)
		_, _ = m.RefreshServerRooms(ctx, serverID)
		for _, w := range worlds {
			if w.WorldID == snap.WorldID {
				return w, worlds, nil
			}
		}
		return protocol.WorldInfo{WorldID: snap.WorldID, Name: snap.Name, WorldType: snap.WorldType}, worlds, nil
	}

	m.mu.RLock()
	mc := m.conns[serverID]
	var cl *clientcore.Client
	if mc != nil {
		cl = mc.client
	}
	m.mu.RUnlock()
	if mc == nil {
		return protocol.WorldInfo{}, nil, errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return protocol.WorldInfo{}, nil, errors.New("server not connected")
	}
	if !cl.CanManageWorlds() {
		return protocol.WorldInfo{}, nil, servercore.ErrAdminRequired
	}

	ctx, finish, err := cl.BeginWorldUpload(ctx)
	if err != nil {
		return protocol.WorldInfo{}, nil, err
	}
	defer finish()
	assetHash := strings.TrimSpace(req.WorldAssetHash)
	glbHash := strings.TrimSpace(req.WorldGlbHash)
	coverHash := strings.TrimSpace(req.CoverHash)

	usdzPath := strings.TrimSpace(req.USDZPath)
	glbPath := strings.TrimSpace(req.GLBPath)
	if usdzPath != "" && glbPath == "" && !req.ClearGLB && glbHash == "" {
		glbPath = servercore.FindExistingCompanionGLB(usdzPath)
	}
	if usdzPath != "" {
		meta, err := cl.UploadWorldAssetFile(ctx, usdzPath, func(sent, total, speed int64) {
			m.bridge.emitUploadProgress(serverID, "asset", usdzPath, sent, total, speed)
		})
		if err != nil {
			return protocol.WorldInfo{}, nil, err
		}
		assetHash = meta.BlobHash
	}
	if glbPath != "" && !req.ClearGLB {
		meta, err := cl.UploadWorldAssetFile(ctx, glbPath, func(sent, total, speed int64) {
			m.bridge.emitUploadProgress(serverID, "glb", glbPath, sent, total, speed)
		})
		if err != nil {
			return protocol.WorldInfo{}, nil, err
		}
		glbHash = meta.BlobHash
	}
	if cp := strings.TrimSpace(req.CoverPath); cp != "" && !req.ClearCover {
		h, _, err := cl.UploadCoverFile(ctx, cp, func(sent, total, speed int64) {
			m.bridge.emitUploadProgress(serverID, "cover", cp, sent, total, speed)
		})
		if err != nil {
			return protocol.WorldInfo{}, nil, err
		}
		coverHash = h
	}

	created, err := cl.CreateWorld(ctx, protocol.WorldCreateRequest{
		WorldID:                  strings.TrimSpace(req.WorldID),
		Name:                     strings.TrimSpace(req.Name),
		Description:              strings.TrimSpace(req.Description),
		AutoCreatePersistentRoom: req.AutoCreatePersistentRoom,
		DefaultMaxPlayers:        req.DefaultMaxPlayers,
		DefaultLayoutType:        req.DefaultLayoutType,
		DefaultRoundRadius:       req.DefaultRoundRadius,
		WorldAssetHash:           assetHash,
		WorldGlbHash:             glbHash,
		WorldRotationDeg:         req.WorldRotationDeg,
		CoverHash:                coverHash,
	})
	if err != nil {
		return protocol.WorldInfo{}, nil, err
	}
	worlds, _ := m.RefreshServerWorlds(ctx, serverID)
	_, _ = m.RefreshServerRooms(ctx, serverID)
	return created, worlds, nil
}

func (m *multiServerManager) UpdateServerWorld(ctx context.Context, serverID, worldID string, req LocalWorldUpsertRequest) (protocol.WorldInfo, []protocol.WorldInfo, error) {
	if err := moderation.Validate(moderation.World, req.Name); err != nil {
		return protocol.WorldInfo{}, nil, err
	}
	wid := strings.TrimSpace(worldID)
	if serverID == embeddedServerConnID {
		if m.bridge == nil || m.bridge.embedded == nil {
			return protocol.WorldInfo{}, nil, errors.New("本地内置服务器不可用")
		}
		snap, err := m.bridge.embedded.UpdateLocalWorld(wid, req)
		if err != nil {
			return protocol.WorldInfo{}, nil, err
		}
		worlds, _ := m.RefreshServerWorlds(ctx, serverID)
		_, _ = m.RefreshServerRooms(ctx, serverID)
		for _, w := range worlds {
			if w.WorldID == snap.WorldID {
				return w, worlds, nil
			}
		}
		return protocol.WorldInfo{WorldID: snap.WorldID, Name: snap.Name, WorldType: snap.WorldType}, worlds, nil
	}

	m.mu.RLock()
	mc := m.conns[serverID]
	var cl *clientcore.Client
	if mc != nil {
		cl = mc.client
	}
	m.mu.RUnlock()
	if mc == nil {
		return protocol.WorldInfo{}, nil, errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return protocol.WorldInfo{}, nil, errors.New("server not connected")
	}
	if !cl.CanManageWorlds() {
		return protocol.WorldInfo{}, nil, servercore.ErrAdminRequired
	}

	ctx, finish, err := cl.BeginWorldUpload(ctx)
	if err != nil {
		return protocol.WorldInfo{}, nil, err
	}
	defer finish()
	assetHash := strings.TrimSpace(req.WorldAssetHash)
	glbHash := strings.TrimSpace(req.WorldGlbHash)
	coverHash := strings.TrimSpace(req.CoverHash)

	if usdzPath := strings.TrimSpace(req.USDZPath); usdzPath != "" {
		meta, err := cl.UploadWorldAssetFile(ctx, usdzPath, func(sent, total, speed int64) {
			m.bridge.emitUploadProgress(serverID, "asset", usdzPath, sent, total, speed)
		})
		if err != nil {
			return protocol.WorldInfo{}, nil, err
		}
		assetHash = meta.BlobHash
	}
	if glbPath := strings.TrimSpace(req.GLBPath); glbPath != "" && !req.ClearGLB {
		meta, err := cl.UploadWorldAssetFile(ctx, glbPath, func(sent, total, speed int64) {
			m.bridge.emitUploadProgress(serverID, "glb", glbPath, sent, total, speed)
		})
		if err != nil {
			return protocol.WorldInfo{}, nil, err
		}
		glbHash = meta.BlobHash
	}
	if cp := strings.TrimSpace(req.CoverPath); cp != "" && !req.ClearCover {
		h, _, err := cl.UploadCoverFile(ctx, cp, func(sent, total, speed int64) {
			m.bridge.emitUploadProgress(serverID, "cover", cp, sent, total, speed)
		})
		if err != nil {
			return protocol.WorldInfo{}, nil, err
		}
		coverHash = h
	}

	var descPtr *string
	if req.Description != "" {
		d := strings.TrimSpace(req.Description)
		descPtr = &d
	}
	updated, err := cl.UpdateWorld(ctx, protocol.WorldUpdateRequest{
		WorldID:                  wid,
		Name:                     strings.TrimSpace(req.Name),
		Description:              descPtr,
		AutoCreatePersistentRoom: req.AutoCreatePersistentRoom,
		DefaultMaxPlayers:        req.DefaultMaxPlayers,
		DefaultLayoutType:        req.DefaultLayoutType,
		DefaultRoundRadius:       req.DefaultRoundRadius,
		WorldAssetHash:           assetHash,
		WorldGlbHash:             glbHash,
		ClearWorldGlb:            req.ClearGLB,
		WorldRotationDeg:         req.WorldRotationDeg,
		CoverHash:                coverHash,
		ClearCover:               req.ClearCover,
	})
	if err != nil {
		return protocol.WorldInfo{}, nil, err
	}
	worlds, _ := m.RefreshServerWorlds(ctx, serverID)
	_, _ = m.RefreshServerRooms(ctx, serverID)
	return updated, worlds, nil
}

func (m *multiServerManager) DeleteServerWorld(ctx context.Context, serverID, worldID string) ([]protocol.WorldInfo, error) {
	wid := strings.TrimSpace(worldID)
	if serverID == embeddedServerConnID {
		if m.bridge == nil || m.bridge.embedded == nil {
			return nil, errors.New("本地内置服务器不可用")
		}
		if err := m.bridge.embedded.DeleteLocalWorld(wid); err != nil {
			return nil, err
		}
		worlds, _ := m.RefreshServerWorlds(ctx, serverID)
		_, _ = m.RefreshServerRooms(ctx, serverID)
		return worlds, nil
	}

	m.mu.RLock()
	mc := m.conns[serverID]
	var cl *clientcore.Client
	if mc != nil {
		cl = mc.client
	}
	m.mu.RUnlock()
	if mc == nil {
		return nil, errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return nil, errors.New("server not connected")
	}
	if !cl.CanManageWorlds() {
		return nil, servercore.ErrAdminRequired
	}
	if err := cl.DeleteWorld(ctx, wid); err != nil {
		return nil, err
	}
	worlds, _ := m.RefreshServerWorlds(ctx, serverID)
	_, _ = m.RefreshServerRooms(ctx, serverID)
	return worlds, nil
}

// JoinRoomByInviteCode resolves a 6-char private invite code on serverID (or across all connected servers when serverID is empty)
// and enters the matched private room.
func (m *multiServerManager) JoinRoomByInviteCode(ctx context.Context, serverID string, inviteCode string) (map[string]any, error) {
	normCode := servercore.NormalizeInviteCode(inviteCode)
	if len(normCode) < servercore.InviteCodeLength {
		return nil, errors.New("请输入有效的 6 位联机码")
	}

	type candidate struct {
		id   string
		addr string
		cl   *clientcore.Client
	}
	m.mu.RLock()
	var targets []candidate
	if strings.TrimSpace(serverID) != "" {
		if mc := m.conns[serverID]; mc != nil && mc.client != nil && mc.client.IsConnected() {
			targets = append(targets, candidate{id: mc.id, addr: mc.addr, cl: mc.client})
		}
	} else {
		for _, id := range m.order {
			if mc := m.conns[id]; mc != nil && mc.client != nil && mc.client.IsConnected() {
				targets = append(targets, candidate{id: mc.id, addr: mc.addr, cl: mc.client})
			}
		}
	}
	oldSrvID := m.activeRoomSrvID
	var oldCl *clientcore.Client
	if oldSrvID != "" {
		if oldMc := m.conns[oldSrvID]; oldMc != nil {
			oldCl = oldMc.client
		}
	}
	m.mu.RUnlock()

	if len(targets) == 0 {
		return nil, errors.New("当前没有已连接的服务器")
	}

	var lastErr error
	for _, t := range targets {
		switched, err := t.cl.JoinRoomWithCode(ctx, 0, normCode)
		if err != nil {
			lastErr = err
			continue
		}
		if oldCl != nil && oldCl != t.cl && oldCl.InRoom() {
			lCtx, lCancel := context.WithTimeout(context.Background(), 4*time.Second)
			_ = oldCl.LeaveRoom(lCtx)
			lCancel()
		}

		m.mu.Lock()
		m.activeRoomSrvID = t.id
		m.bridge.setActiveRoomClient(t.cl, t.id)
		m.mu.Unlock()

		m.bridge.setLocalTransform(switched.SpawnTransform)
		m.bridge.botGateway.SetRoomWorld(switched.Room.RoomID, switched.Room.WorldType, switched.Room.WorldOwnerPlayerID, switched.Room.WorldOwnerName)
		if m.bridge.isBotActive() {
			go func(cl *clientcore.Client) {
				_ = cl.SetWorldSubscribed(true)
			}(t.cl)
		}
		m.emitConnectionsUpdated()

		res := map[string]any{
			"serverId":       t.id,
			"serverAddr":     t.addr,
			"playerId":       t.cl.PlayerID(),
			"uuid":           t.cl.PlayerUUID(),
			"clientType":     int(m.bridge.effectiveClientType()),
			"isAdmin":        t.cl.IsAdmin(),
			"inRoom":         true,
			"room":           switched.Room,
			"seatIndex":      switched.SeatIndex,
			"spawnTransform": switched.SpawnTransform,
			"players":        switched.Players,
			"encrypted":      t.cl.IsEncrypted(),
		}
		if switched.Browser != nil {
			res["browser"] = switched.Browser
			m.bridge.emitBrowserState(t.id, *switched.Browser)
		}
		return res, nil
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, servercore.ErrInvalidInviteCode
}

func (m *multiServerManager) VerifyServerWorldAdmin(ctx context.Context, serverID, password string) error {
	if serverID == embeddedServerConnID {
		return nil
	}
	m.mu.RLock()
	mc := m.conns[serverID]
	var cl *clientcore.Client
	if mc != nil {
		cl = mc.client
	}
	m.mu.RUnlock()
	if mc == nil {
		return errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return errors.New("server not connected")
	}
	if err := cl.VerifyWorldAdminPassword(ctx, password); err != nil {
		return err
	}
	m.emitConnectionsUpdated()
	return nil
}

// --- Local HTTP Bridge handlers for Worlds & Invite-Code Join ---

func (b *localBridge) handleServerWorldAdminAuth(w http.ResponseWriter, r *http.Request) {
	id := normalizeBridgeServerID(r.PathValue("id"))
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if err := b.multiMgr.VerifyServerWorldAdmin(r.Context(), id, req.Password); err != nil {
		status := http.StatusForbidden
		msg := err.Error()
		if strings.Contains(msg, "RATE_LIMITED") {
			status = http.StatusTooManyRequests
		} else if strings.Contains(msg, "INVALID_ADMIN_PASSWORD") || strings.Contains(msg, "密码错误") {
			status = http.StatusUnauthorized
		} else if strings.Contains(msg, "not found") {
			status = http.StatusNotFound
		}
		writeBridgeJSON(w, status, map[string]string{"error": msg})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"serverId":           id,
		"worldAdminUnlocked": true,
	})
}

func (b *localBridge) handleServerWorldsGet(w http.ResponseWriter, r *http.Request) {
	id := normalizeBridgeServerID(r.PathValue("id"))
	worlds, err := b.multiMgr.RefreshServerWorlds(r.Context(), id)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if worlds == nil {
		worlds = []protocol.WorldInfo{}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"serverId": id,
		"worlds":   worlds,
	})
}

func (b *localBridge) handleServerWorldCreate(w http.ResponseWriter, r *http.Request) {
	id := normalizeBridgeServerID(r.PathValue("id"))
	var req LocalWorldUpsertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	created, worlds, err := b.multiMgr.CreateServerWorld(r.Context(), id, req)
	if err != nil {
		writeBridgeJSON(w, worldAdminHTTPStatus(err), map[string]string{"error": err.Error()})
		return
	}
	if worlds == nil {
		worlds = []protocol.WorldInfo{}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"serverId": id,
		"world":    created,
		"worlds":   worlds,
	})
}

func (b *localBridge) handleServerWorldUpdate(w http.ResponseWriter, r *http.Request) {
	id := normalizeBridgeServerID(r.PathValue("id"))
	wid := strings.TrimSpace(r.PathValue("worldId"))
	var req LocalWorldUpsertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	updated, worlds, err := b.multiMgr.UpdateServerWorld(r.Context(), id, wid, req)
	if err != nil {
		writeBridgeJSON(w, worldAdminHTTPStatus(err), map[string]string{"error": err.Error()})
		return
	}
	if worlds == nil {
		worlds = []protocol.WorldInfo{}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"serverId": id,
		"world":    updated,
		"worlds":   worlds,
	})
}

func (b *localBridge) handleServerWorldDelete(w http.ResponseWriter, r *http.Request) {
	id := normalizeBridgeServerID(r.PathValue("id"))
	wid := strings.TrimSpace(r.PathValue("worldId"))
	worlds, err := b.multiMgr.DeleteServerWorld(r.Context(), id, wid)
	if err != nil {
		writeBridgeJSON(w, worldAdminHTTPStatus(err), map[string]string{"error": err.Error()})
		return
	}
	if worlds == nil {
		worlds = []protocol.WorldInfo{}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"serverId":       id,
		"deletedWorldId": wid,
		"worlds":         worlds,
	})
}

func (b *localBridge) handleRoomJoinByCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServerID   string `json:"serverId"`
		InviteCode string `json:"inviteCode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	res, err := b.multiMgr.JoinRoomByInviteCode(r.Context(), normalizeBridgeServerID(req.ServerID), req.InviteCode)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, servercore.ErrInviteCodeRateLimited) || strings.Contains(err.Error(), "RATE_LIMITED") {
			status = http.StatusTooManyRequests
		} else if errors.Is(err, servercore.ErrInvalidInviteCode) || strings.Contains(err.Error(), "INVALID_INVITE_CODE") {
			status = http.StatusNotFound
		}
		writeBridgeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, res)
}

func worldAdminHTTPStatus(err error) int {
	switch {
	case errors.Is(err, servercore.ErrAdminRequired),
		errors.Is(err, servercore.ErrWorldProtected),
		errors.Is(err, servercore.ErrUSDWorldDisabled):
		return http.StatusForbidden
	case errors.Is(err, servercore.ErrWorldNotFound):
		return http.StatusNotFound
	default:
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "forbidden") {
			return http.StatusForbidden
		}
		if strings.Contains(msg, "not found") {
			return http.StatusNotFound
		}
		return http.StatusBadRequest
	}
}
