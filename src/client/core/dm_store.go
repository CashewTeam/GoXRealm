package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"vrmlanserver/src/shared/protocol"
)

const maxDMRecordsPerPeer = 200

// DMRecord represents a single persisted direct message entry on the client.
type DMRecord struct {
	MessageID   string `json:"messageId,omitempty"`
	ClientMsgID string `json:"clientMsgId,omitempty"`
	PeerUUID    string `json:"peerUuid"`
	FromUUID    string `json:"fromUuid"`
	FromName    string `json:"fromName"`
	Text        string `json:"text"`
	Timestamp   int64  `json:"timestamp"`
	ServerID    string `json:"serverId,omitempty"`
	ServerAddr  string `json:"serverAddr,omitempty"`
	Outgoing    bool   `json:"outgoing"`
	Delivered   bool   `json:"delivered"`
	Error       string `json:"error,omitempty"`
}

// DMConversationSummary summarizes a direct-message conversation thread for UI lists.
type DMConversationSummary struct {
	PeerUUID      string `json:"peerUuid"`
	PeerName      string `json:"peerName"`
	LastText      string `json:"lastText"`
	LastTimestamp int64  `json:"lastTimestamp"`
	LastServerID  string `json:"lastServerId,omitempty"`
	UnreadCount   int    `json:"unreadCount"`
	MessageCount  int    `json:"messageCount"`
}

type dmThread struct {
	PeerUUID    string     `json:"peerUuid"`
	PeerName    string     `json:"peerName"`
	UnreadCount int        `json:"unreadCount"`
	Messages    []DMRecord `json:"messages"`
}

type dmStoreFile struct {
	Owners map[string]map[string]*dmThread `json:"owners"` // ownerUUID -> peerUUID -> thread
}

// DMStore persists direct-message conversation history atomically to dm_history.json.
type DMStore struct {
	mu   sync.Mutex
	path string
	data dmStoreFile
}

func DMStorePathForConfig(configPath string) string {
	trimmed := strings.TrimSpace(configPath)
	if trimmed == "" {
		return "dm_history.json"
	}
	return filepath.Join(filepath.Dir(trimmed), "dm_history.json")
}

func NewDMStore(path string) *DMStore {
	s := &DMStore{
		path: strings.TrimSpace(path),
		data: dmStoreFile{Owners: make(map[string]map[string]*dmThread)},
	}
	s.load()
	return s
}

func (s *DMStore) load() {
	if s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var parsed dmStoreFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return
	}
	if parsed.Owners == nil {
		parsed.Owners = make(map[string]map[string]*dmThread)
	}
	s.data = parsed
}

func (s *DMStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	encoded, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	tmpPath := s.path + ".tmp"
	if err := os.WriteFile(tmpPath, encoded, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		// On Windows overwrite fallback if Rename fails across locks
		if writeErr := os.WriteFile(s.path, encoded, 0o644); writeErr != nil {
			_ = os.Remove(tmpPath)
			return writeErr
		}
		_ = os.Remove(tmpPath)
	}
	return nil
}

func normalizeOwnerKey(ownerUUID string) string {
	n := protocol.NormalizeUUID(ownerUUID)
	if n == "" {
		return "default"
	}
	return n
}

func (s *DMStore) ensureThreadLocked(ownerUUID, peerUUID, peerName string) *dmThread {
	ok := normalizeOwnerKey(ownerUUID)
	pk := protocol.NormalizeUUID(peerUUID)
	if pk == "" {
		return nil
	}
	if s.data.Owners == nil {
		s.data.Owners = make(map[string]map[string]*dmThread)
	}
	peers := s.data.Owners[ok]
	if peers == nil {
		peers = make(map[string]*dmThread)
		s.data.Owners[ok] = peers
	}
	th := peers[pk]
	if th == nil {
		th = &dmThread{PeerUUID: pk, PeerName: strings.TrimSpace(peerName)}
		peers[pk] = th
	}
	if n := strings.TrimSpace(peerName); n != "" {
		th.PeerName = n
	} else if th.PeerName == "" {
		th.PeerName = "Player"
	}
	return th
}

func (s *DMStore) Append(ownerUUID string, rec DMRecord, peerName string, incrementUnread bool) (DMRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec.PeerUUID = protocol.NormalizeUUID(rec.PeerUUID)
	if rec.PeerUUID == "" {
		return DMRecord{}, errors.New("peerUuid is required")
	}
	if rec.Timestamp == 0 {
		rec.Timestamp = time.Now().UnixMilli()
	}
	if f := protocol.NormalizeUUID(rec.FromUUID); f != "" {
		rec.FromUUID = f
	}
	rec.FromName = strings.TrimSpace(rec.FromName)

	th := s.ensureThreadLocked(ownerUUID, rec.PeerUUID, peerName)
	if th == nil {
		return DMRecord{}, errors.New("invalid peerUuid")
	}
	// Deduplicate by MessageID if already recorded
	if rec.MessageID != "" {
		for i := len(th.Messages) - 1; i >= 0; i-- {
			if th.Messages[i].MessageID == rec.MessageID {
				return th.Messages[i], nil
			}
		}
	}

	th.Messages = append(th.Messages, rec)
	if len(th.Messages) > maxDMRecordsPerPeer {
		trim := len(th.Messages) - maxDMRecordsPerPeer
		th.Messages = append([]DMRecord(nil), th.Messages[trim:]...)
	}
	if incrementUnread {
		th.UnreadCount++
	}
	return rec, s.saveLocked()
}

func (s *DMStore) UpdateAck(ownerUUID, peerUUID, clientMsgID, msgID string, delivered bool, errReason string) (DMRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ok := normalizeOwnerKey(ownerUUID)
	pk := protocol.NormalizeUUID(peerUUID)
	if pk == "" || clientMsgID == "" {
		return DMRecord{}, false
	}
	peers := s.data.Owners[ok]
	if peers == nil {
		return DMRecord{}, false
	}
	th := peers[pk]
	if th == nil {
		return DMRecord{}, false
	}
	for i := len(th.Messages) - 1; i >= 0; i-- {
		if th.Messages[i].ClientMsgID == clientMsgID {
			if msgID != "" {
				th.Messages[i].MessageID = msgID
			}
			th.Messages[i].Delivered = delivered
			th.Messages[i].Error = errReason
			_ = s.saveLocked()
			return th.Messages[i], true
		}
	}
	return DMRecord{}, false
}

func (s *DMStore) MarkRead(ownerUUID, peerUUID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ok := normalizeOwnerKey(ownerUUID)
	pk := protocol.NormalizeUUID(peerUUID)
	if peers := s.data.Owners[ok]; peers != nil {
		if th := peers[pk]; th != nil && th.UnreadCount != 0 {
			th.UnreadCount = 0
			_ = s.saveLocked()
		}
	}
}

func (s *DMStore) History(ownerUUID, peerUUID string) []DMRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	ok := normalizeOwnerKey(ownerUUID)
	pk := protocol.NormalizeUUID(peerUUID)
	peers := s.data.Owners[ok]
	if peers == nil {
		return nil
	}
	th := peers[pk]
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	out := make([]DMRecord, len(th.Messages))
	copy(out, th.Messages)
	return out
}

func (s *DMStore) Conversations(ownerUUID string) []DMConversationSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	ok := normalizeOwnerKey(ownerUUID)
	peers := s.data.Owners[ok]
	if len(peers) == 0 {
		return nil
	}
	out := make([]DMConversationSummary, 0, len(peers))
	for _, th := range peers {
		if th == nil || len(th.Messages) == 0 {
			continue
		}
		last := th.Messages[len(th.Messages)-1]
		name := th.PeerName
		if name == "" && !last.Outgoing && last.FromName != "" {
			name = last.FromName
		}
		if name == "" {
			name = "Player"
		}
		out = append(out, DMConversationSummary{
			PeerUUID:      th.PeerUUID,
			PeerName:      name,
			LastText:      last.Text,
			LastTimestamp: last.Timestamp,
			LastServerID:  last.ServerID,
			UnreadCount:   th.UnreadCount,
			MessageCount:  len(th.Messages),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastTimestamp != out[j].LastTimestamp {
			return out[i].LastTimestamp > out[j].LastTimestamp
		}
		return out[i].PeerUUID < out[j].PeerUUID
	})
	return out
}
