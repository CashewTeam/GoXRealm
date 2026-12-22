package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/protocol"
)

func (h *MobileHub) emitWorldsUpdated(serverID string, worlds []protocol.WorldInfo) {
	if l := h.getListener(); l != nil {
		if worlds == nil {
			worlds = []protocol.WorldInfo{}
		}
		b, _ := json.Marshal(worlds)
		l.OnServerWorldsUpdated(serverID, string(b))
	}
}

func (h *MobileHub) emitUploadProgress(serverID, stage, filePath string, sent, total, speed int64) {
	if l := h.getListener(); l != nil {
		l.OnUploadProgress(serverID, stage, filepath.Base(strings.TrimSpace(filePath)), sent, total, speed)
	}
}

func (h *MobileHub) FetchServerWorldsJSON(serverID string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	if strings.TrimSpace(serverID) == "" {
		h.mu.RLock()
		ids := make([]string, 0, len(h.order))
		for _, id := range h.order {
			if mc := h.conns[id]; mc != nil && mc.client != nil && mc.client.IsConnected() {
				ids = append(ids, id)
			}
		}
		h.mu.RUnlock()
		var lastErr error
		for _, id := range ids {
			if _, err := h.FetchServerWorldsJSON(id, timeoutMs); err != nil {
				lastErr = err
			}
		}
		if lastErr != nil && len(ids) == 1 {
			return "[]", lastErr
		}
		return "[]", nil
	}

	h.mu.RLock()
	mc := h.conns[serverID]
	if mc == nil {
		h.mu.RUnlock()
		return "", errors.New("server not found")
	}
	cl := mc.client
	connected := cl != nil && cl.IsConnected()
	h.mu.RUnlock()

	if !connected {
		return "", errors.New("server not connected")
	}
	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	worlds, err := cl.FetchWorlds(ctx)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	if mc2 := h.conns[serverID]; mc2 != nil {
		mc2.worlds = worlds
	}
	h.mu.Unlock()
	h.emitWorldsUpdated(serverID, worlds)
	h.emitConnectionsChanged()
	if len(worlds) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(worlds)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CreateServerWorldJSON creates a world on "__embedded__" (direct local file indexing)
// or on a remote server where this user is an admin (streaming HTTP upload + WS world_create).
func (h *MobileHub) CreateServerWorldJSON(serverID string, reqJSON string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = int(clientcore.AssetUploadTimeout.Milliseconds())
	}
	h.mu.RLock()
	mc := h.conns[serverID]
	var cl *clientcore.Client
	isEmbedded := serverID == embeddedServerConnID
	if mc != nil {
		cl = mc.client
		isEmbedded = isEmbedded || mc.isEmbedded
	}
	h.mu.RUnlock()

	if isEmbedded {
		if emb := currentActiveEmbeddedServer(); emb != nil && emb.IsRunning() {
			out, err := emb.CreateLocalWorldJSON(reqJSON)
			if err != nil {
				return "", err
			}
			_, _ = h.FetchServerWorldsJSON(serverID, 4000)
			_, _ = h.FetchServerRoomsJSON(serverID, 4000)
			return out, nil
		}
	}

	if mc == nil {
		return "", errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return "", errors.New("server not connected")
	}
	if !cl.CanManageWorlds() {
		return "", servercore.ErrAdminRequired
	}

	var req localEmbeddedWorldUpsertReq
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "", err
	}
	if err := moderation.Validate(moderation.World, req.Name); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	ctx, finish, err := cl.BeginWorldUpload(ctx)
	if err != nil {
		return "", err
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
			h.emitUploadProgress(serverID, "asset", usdzPath, sent, total, speed)
		})
		if err != nil {
			return "", err
		}
		assetHash = meta.BlobHash
	}
	if glbPath != "" && !req.ClearGLB {
		meta, err := cl.UploadWorldAssetFile(ctx, glbPath, func(sent, total, speed int64) {
			h.emitUploadProgress(serverID, "glb", glbPath, sent, total, speed)
		})
		if err != nil {
			return "", err
		}
		glbHash = meta.BlobHash
	}
	if cp := strings.TrimSpace(req.CoverPath); cp != "" && !req.ClearCover {
		hash, _, err := cl.UploadCoverFile(ctx, cp, func(sent, total, speed int64) {
			h.emitUploadProgress(serverID, "cover", cp, sent, total, speed)
		})
		if err != nil {
			return "", err
		}
		coverHash = hash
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
		return "", err
	}
	_, _ = h.FetchServerWorldsJSON(serverID, 4000)
	_, _ = h.FetchServerRoomsJSON(serverID, 4000)
	b, _ := json.Marshal(created)
	return string(b), nil
}

// UpdateServerWorldJSON edits a world on "__embedded__" or a remote server (admin streaming upload + WS world_update).
func (h *MobileHub) UpdateServerWorldJSON(serverID string, worldID string, reqJSON string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = int(clientcore.AssetUploadTimeout.Milliseconds())
	}
	wid := strings.TrimSpace(worldID)
	h.mu.RLock()
	mc := h.conns[serverID]
	var cl *clientcore.Client
	isEmbedded := serverID == embeddedServerConnID
	if mc != nil {
		cl = mc.client
		isEmbedded = isEmbedded || mc.isEmbedded
	}
	h.mu.RUnlock()

	if isEmbedded {
		if emb := currentActiveEmbeddedServer(); emb != nil && emb.IsRunning() {
			out, err := emb.UpdateLocalWorldJSON(wid, reqJSON)
			if err != nil {
				return "", err
			}
			_, _ = h.FetchServerWorldsJSON(serverID, 4000)
			_, _ = h.FetchServerRoomsJSON(serverID, 4000)
			return out, nil
		}
	}

	if mc == nil {
		return "", errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return "", errors.New("server not connected")
	}
	if !cl.CanManageWorlds() {
		return "", servercore.ErrAdminRequired
	}

	var req localEmbeddedWorldUpsertReq
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "", err
	}
	if err := moderation.Validate(moderation.World, req.Name); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	ctx, finish, err := cl.BeginWorldUpload(ctx)
	if err != nil {
		return "", err
	}
	defer finish()
	assetHash := strings.TrimSpace(req.WorldAssetHash)
	glbHash := strings.TrimSpace(req.WorldGlbHash)
	coverHash := strings.TrimSpace(req.CoverHash)

	if usdzPath := strings.TrimSpace(req.USDZPath); usdzPath != "" {
		meta, err := cl.UploadWorldAssetFile(ctx, usdzPath, func(sent, total, speed int64) {
			h.emitUploadProgress(serverID, "asset", usdzPath, sent, total, speed)
		})
		if err != nil {
			return "", err
		}
		assetHash = meta.BlobHash
	}
	if glbPath := strings.TrimSpace(req.GLBPath); glbPath != "" && !req.ClearGLB {
		meta, err := cl.UploadWorldAssetFile(ctx, glbPath, func(sent, total, speed int64) {
			h.emitUploadProgress(serverID, "glb", glbPath, sent, total, speed)
		})
		if err != nil {
			return "", err
		}
		glbHash = meta.BlobHash
	}
	if cp := strings.TrimSpace(req.CoverPath); cp != "" && !req.ClearCover {
		hash, _, err := cl.UploadCoverFile(ctx, cp, func(sent, total, speed int64) {
			h.emitUploadProgress(serverID, "cover", cp, sent, total, speed)
		})
		if err != nil {
			return "", err
		}
		coverHash = hash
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
		return "", err
	}
	_, _ = h.FetchServerWorldsJSON(serverID, 4000)
	_, _ = h.FetchServerRoomsJSON(serverID, 4000)
	b, _ := json.Marshal(updated)
	return string(b), nil
}

func (h *MobileHub) DeleteServerWorld(serverID string, worldID string, timeoutMs int) error {
	if timeoutMs <= 0 {
		timeoutMs = 8000
	}
	wid := strings.TrimSpace(worldID)
	h.mu.RLock()
	mc := h.conns[serverID]
	var cl *clientcore.Client
	isEmbedded := serverID == embeddedServerConnID
	if mc != nil {
		cl = mc.client
		isEmbedded = isEmbedded || mc.isEmbedded
	}
	h.mu.RUnlock()

	if isEmbedded {
		if emb := currentActiveEmbeddedServer(); emb != nil && emb.IsRunning() {
			if err := emb.DeleteLocalWorld(wid); err != nil {
				return err
			}
			_, _ = h.FetchServerWorldsJSON(serverID, 4000)
			_, _ = h.FetchServerRoomsJSON(serverID, 4000)
			return nil
		}
	}

	if mc == nil {
		return errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return errors.New("server not connected")
	}
	if !cl.CanManageWorlds() {
		return servercore.ErrAdminRequired
	}
	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	if err := cl.DeleteWorld(ctx, wid); err != nil {
		return err
	}
	_, _ = h.FetchServerWorldsJSON(serverID, 4000)
	_, _ = h.FetchServerRoomsJSON(serverID, 4000)
	return nil
}

// VerifyServerWorldAdmin verifies the remote server's admin password on the active connection
// to unlock remote world creation/editing/deletion and asset uploads.
func (h *MobileHub) VerifyServerWorldAdmin(serverID string, password string, timeoutMs int) error {
	if timeoutMs <= 0 {
		timeoutMs = 8000
	}
	h.mu.RLock()
	mc := h.conns[serverID]
	var cl *clientcore.Client
	isEmbedded := serverID == embeddedServerConnID
	if mc != nil {
		cl = mc.client
		isEmbedded = isEmbedded || mc.isEmbedded
	}
	h.mu.RUnlock()
	if isEmbedded {
		return nil
	}
	if mc == nil {
		return errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return errors.New("server not connected")
	}
	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	if err := cl.VerifyWorldAdminPassword(ctx, password); err != nil {
		return err
	}
	h.emitConnectionsChanged()
	return nil
}

// JoinRoomByInviteCodeJSON joins a private room using a 6-char invite code on serverID
// (or across all connected servers when serverID is empty).
func (h *MobileHub) JoinRoomByInviteCodeJSON(serverID string, inviteCode string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 10000
	}
	normCode := servercore.NormalizeInviteCode(inviteCode)
	if len(normCode) < servercore.InviteCodeLength {
		return "", errors.New("请输入有效的 6 位联机码")
	}

	type cand struct {
		id   string
		addr string
		cl   *clientcore.Client
	}
	h.mu.RLock()
	var targets []cand
	if strings.TrimSpace(serverID) != "" {
		if mc := h.conns[serverID]; mc != nil && mc.client != nil && mc.client.IsConnected() {
			targets = append(targets, cand{id: mc.id, addr: mc.addr, cl: mc.client})
		}
	} else {
		for _, id := range h.order {
			if mc := h.conns[id]; mc != nil && mc.client != nil && mc.client.IsConnected() {
				targets = append(targets, cand{id: mc.id, addr: mc.addr, cl: mc.client})
			}
		}
	}
	oldSrvID := h.activeRoomSrvID
	var oldCl *clientcore.Client
	if oldSrvID != "" {
		if oldMc := h.conns[oldSrvID]; oldMc != nil {
			oldCl = oldMc.client
		}
	}
	h.mu.RUnlock()

	if len(targets) == 0 {
		return "", errors.New("当前没有已连接的服务器")
	}

	var lastErr error
	for _, t := range targets {
		ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
		switched, err := t.cl.JoinRoomWithCode(ctx, 0, normCode)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		if oldCl != nil && oldCl != t.cl && oldCl.InRoom() {
			lCtx, lCancel := context.WithTimeout(h.rootCtx, 4*time.Second)
			_ = oldCl.LeaveRoom(lCtx)
			lCancel()
		}

		h.mu.Lock()
		h.activeRoomSrvID = t.id
		h.mu.Unlock()

		payload := map[string]any{
			"serverId":       t.id,
			"serverAddr":     t.addr,
			"playerId":       t.cl.PlayerID(),
			"uuid":           t.cl.PlayerUUID(),
			"clientType":     int(protocol.ClientTypeXR),
			"isAdmin":        t.cl.IsAdmin(),
			"inRoom":         true,
			"room":           switched.Room,
			"seatIndex":      switched.SeatIndex,
			"spawnTransform": switched.SpawnTransform,
			"players":        switched.Players,
			"encrypted":      t.cl.IsEncrypted(),
		}
		if switched.Browser != nil {
			payload["browser"] = switched.Browser
		}
		raw, _ := json.Marshal(payload)
		h.emitConnectionsChanged()
		if l := h.getListener(); l != nil {
			l.OnRoomJoined(t.id, string(raw))
		}
		return string(raw), nil
	}

	if lastErr != nil {
		return "", lastErr
	}
	return "", servercore.ErrInvalidInviteCode
}
