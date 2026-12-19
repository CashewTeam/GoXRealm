package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/protocol"
)

// UploadedWorldAssetMeta mirrors server/core.WorldAssetMeta returned by POST /api/v1/admin/world-assets.
type UploadedWorldAssetMeta struct {
	BlobHash    string `json:"blobHash"`
	PlainHash   string `json:"plainHash"`
	PlainSize   int64  `json:"plainSize"`
	CipherSize  int64  `json:"cipherSize"`
	FileName    string `json:"fileName"`
	AssetKind   string `json:"assetKind,omitempty"`
	BundleScene string `json:"bundleScene,omitempty"`
}

type progressReader struct {
	r        io.Reader
	total    int64
	sent     int64
	lastEmit time.Time
	onProg   func(sent, total int64)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.sent += int64(n)
		if p.onProg != nil {
			now := time.Now()
			if p.sent >= p.total || now.Sub(p.lastEmit) >= 100*time.Millisecond {
				p.lastEmit = now
				p.onProg(p.sent, p.total)
			}
		}
	}
	return n, err
}

// SyncFriends sends the client's local friend UUID list to the server so mutual-friend
// private room visibility updates immediately.
func (c *Client) SyncFriends(friendUUIDs []string) error {
	clean := make([]string, 0, len(friendUUIDs))
	seen := make(map[string]struct{}, len(friendUUIDs))
	for _, raw := range friendUUIDs {
		norm := protocol.NormalizeUUID(raw)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		clean = append(clean, norm)
	}
	raw, err := protocol.MarshalEnvelope(protocol.TypeFriendListSync, c.seqText.Add(1), protocol.FriendListSyncRequest{
		FriendUUIDs: clean,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// RequestWorldList requests the viewer-filtered world list over WebSocket.
func (c *Client) RequestWorldList(ctx context.Context) ([]protocol.WorldInfo, error) {
	env, err := c.sendRequestAndWait(ctx, protocol.TypeWorldList, struct{}{})
	if err != nil {
		return nil, err
	}
	var res protocol.WorldsResponse
	if err := json.Unmarshal(env.Data, &res); err != nil {
		return nil, err
	}
	if res.Worlds == nil {
		res.Worlds = []protocol.WorldInfo{}
	}
	return res.Worlds, nil
}

// FetchWorlds retrieves the world catalog over WebSocket (viewer-filtered) with HTTP GET /api/v1/worlds fallback.
func (c *Client) FetchWorlds(ctx context.Context) ([]protocol.WorldInfo, error) {
	if c.IsConnected() {
		if worlds, err := c.RequestWorldList(ctx); err == nil {
			return worlds, nil
		}
	}
	httpBase := c.ServerHTTPBase()
	if httpBase == "" {
		return nil, errors.New("not connected")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpBase+"/api/v1/worlds", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET /api/v1/worlds returned %d", resp.StatusCode)
	}
	var out protocol.WorldsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Worlds == nil {
		out.Worlds = []protocol.WorldInfo{}
	}
	return out.Worlds, nil
}

// JoinRoomWithCode enters a room by roomID or 6-char private inviteCode (roomID may be 0 when inviteCode is provided).
func (c *Client) JoinRoomWithCode(ctx context.Context, roomID uint32, inviteCode string) (protocol.RoomSwitchedData, error) {
	env, err := c.sendRequestAndWait(ctx, protocol.TypeRoomJoin, protocol.RoomJoinRequest{
		RoomID:     roomID,
		InviteCode: strings.TrimSpace(inviteCode),
	})
	if err != nil {
		return protocol.RoomSwitchedData{}, err
	}
	var switched protocol.RoomSwitchedData
	if err := json.Unmarshal(env.Data, &switched); err != nil {
		return protocol.RoomSwitchedData{}, err
	}
	return switched, nil
}

// SwitchRoomWithCode switches an in-room player to target roomID or private inviteCode.
func (c *Client) SwitchRoomWithCode(ctx context.Context, roomID uint32, inviteCode string) (protocol.RoomSwitchedData, error) {
	env, err := c.sendRequestAndWait(ctx, protocol.TypeRoomSwitch, protocol.RoomSwitchRequest{
		RoomID:     roomID,
		InviteCode: strings.TrimSpace(inviteCode),
	})
	if err != nil {
		return protocol.RoomSwitchedData{}, err
	}
	var switched protocol.RoomSwitchedData
	if err := json.Unmarshal(env.Data, &switched); err != nil {
		return protocol.RoomSwitchedData{}, err
	}
	return switched, nil
}

// CreateWorld sends world_create over authenticated admin WS signaling.
func (c *Client) CreateWorld(ctx context.Context, req protocol.WorldCreateRequest) (protocol.WorldInfo, error) {
	env, err := c.sendRequestAndWait(ctx, protocol.TypeWorldCreate, req)
	if err != nil {
		return protocol.WorldInfo{}, err
	}
	var res protocol.WorldCreatedData
	if err := json.Unmarshal(env.Data, &res); err != nil {
		return protocol.WorldInfo{}, err
	}
	return res.World, nil
}

// UpdateWorld sends world_update over authenticated admin WS signaling.
func (c *Client) UpdateWorld(ctx context.Context, req protocol.WorldUpdateRequest) (protocol.WorldInfo, error) {
	env, err := c.sendRequestAndWait(ctx, protocol.TypeWorldUpdate, req)
	if err != nil {
		return protocol.WorldInfo{}, err
	}
	var res protocol.WorldUpdatedData
	if err := json.Unmarshal(env.Data, &res); err != nil {
		return protocol.WorldInfo{}, err
	}
	return res.World, nil
}

// DeleteWorld sends world_delete over authenticated admin WS signaling.
func (c *Client) DeleteWorld(ctx context.Context, worldID string) error {
	_, err := c.sendRequestAndWait(ctx, protocol.TypeWorldDelete, protocol.WorldDeleteRequest{
		WorldID: strings.TrimSpace(worldID),
	})
	return err
}

// VerifyWorldAdminPassword proves knowledge of the server's admin password bound to this session's token
// to unlock remote world management (world_create/world_update/world_delete & asset/cover uploads).
func (c *Client) VerifyWorldAdminPassword(ctx context.Context, password string) error {
	tok := c.SessionToken()
	if !c.IsConnected() || tok == "" {
		return errors.New("server not connected")
	}
	if password == "" {
		return errors.New("管理密码不能为空")
	}
	proof := vrmcrypto.ComputeAdminAuth(password, tok)
	env, err := c.sendRequestAndWait(ctx, protocol.TypeAdminAuth, protocol.AdminAuthRequest{
		AdminAuth: proof,
	})
	if err != nil {
		return err
	}
	var res protocol.AdminAuthResultData
	if err := json.Unmarshal(env.Data, &res); err != nil {
		return err
	}
	if !res.OK || !res.WorldAdmin {
		if res.Message != "" {
			return errors.New(res.Message)
		}
		return errors.New("管理密码验证失败")
	}
	c.mu.Lock()
	c.worldAdminUnlocked = true
	c.mu.Unlock()
	return nil
}

// UploadWorldAssetFile streams a local .bundle/.usdz/.glb file to POST /api/v1/admin/world-assets
// using this admin session's X-Session-Token without buffering the full file in RAM.
func (c *Client) UploadWorldAssetFile(ctx context.Context, filePath string, onProgress func(sent, total int64)) (UploadedWorldAssetMeta, error) {
	cleanPath := strings.TrimSpace(filePath)
	if cleanPath == "" {
		return UploadedWorldAssetMeta{}, errors.New("world asset file path is empty")
	}
	httpBase := c.ServerHTTPBase()
	tok := c.SessionToken()
	if httpBase == "" || tok == "" {
		return UploadedWorldAssetMeta{}, errors.New("not connected or missing session token")
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return UploadedWorldAssetMeta{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return UploadedWorldAssetMeta{}, errors.New("invalid world asset file")
	}
	if onProgress != nil {
		onProgress(0, info.Size())
	}
	pr := &progressReader{
		r:        f,
		total:    info.Size(),
		onProg:   onProgress,
		lastEmit: time.Now(),
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, httpBase+"/api/v1/admin/world-assets", pr)
	if err != nil {
		return UploadedWorldAssetMeta{}, err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Session-Token", tok)
	req.Header.Set("X-Filename", url.QueryEscape(filepath.Base(cleanPath)))

	hc := &http.Client{Timeout: 0} // bounded by ctx
	resp, err := hc.Do(req)
	if err != nil {
		return UploadedWorldAssetMeta{}, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errObj map[string]any
		if json.Unmarshal(raw, &errObj) == nil {
			if msg, ok := errObj["error"].(string); ok && msg != "" {
				return UploadedWorldAssetMeta{}, errors.New(msg)
			}
		}
		return UploadedWorldAssetMeta{}, fmt.Errorf("upload world asset failed (%d)", resp.StatusCode)
	}
	var meta UploadedWorldAssetMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return UploadedWorldAssetMeta{}, err
	}
	if onProgress != nil {
		onProgress(info.Size(), info.Size())
	}
	return meta, nil
}

// UploadCoverFile streams a local PNG/JPEG/WebP image to POST /api/v1/admin/covers using X-Session-Token.
func (c *Client) UploadCoverFile(ctx context.Context, filePath string) (string, string, error) {
	cleanPath := strings.TrimSpace(filePath)
	if cleanPath == "" {
		return "", "", errors.New("cover file path is empty")
	}
	httpBase := c.ServerHTTPBase()
	tok := c.SessionToken()
	if httpBase == "" || tok == "" {
		return "", "", errors.New("not connected or missing session token")
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return "", "", errors.New("invalid cover image file")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, httpBase+"/api/v1/admin/covers", f)
	if err != nil {
		return "", "", err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Session-Token", tok)
	req.Header.Set("X-Filename", url.QueryEscape(filepath.Base(cleanPath)))

	hc := &http.Client{Timeout: 60 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errObj map[string]any
		if json.Unmarshal(raw, &errObj) == nil {
			if msg, ok := errObj["error"].(string); ok && msg != "" {
				return "", "", errors.New(msg)
			}
		}
		return "", "", fmt.Errorf("upload cover failed (%d)", resp.StatusCode)
	}
	var out struct {
		CoverHash string `json:"coverHash"`
		CoverURL  string `json:"coverUrl"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", "", err
	}
	return out.CoverHash, out.CoverURL, nil
}
