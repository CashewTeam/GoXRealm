package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const maxBotStoredPhotos = 50

type botPhotoRecord struct {
	ID          string                 `json:"id"`
	PlayerID    uint32                 `json:"playerId"`
	Name        string                 `json:"name"`
	RoomID      uint32                 `json:"roomId"`
	SeatIndex   int                    `json:"seatIndex,omitempty"`
	MimeType    string                 `json:"mimeType"`
	Width       int                    `json:"width,omitempty"`
	Height      int                    `json:"height,omitempty"`
	Bytes       int                    `json:"bytes"`
	FilePath    string                 `json:"filePath"`
	DownloadURL string                 `json:"downloadUrl"`
	Timestamp   int64                  `json:"timestamp"`
	Consumed    bool                   `json:"consumed"`
	NearbyWorld *botNearbyWorldContext `json:"nearbyWorld,omitempty"`
}

// botPhotoStore persists incoming player-captured JPEG photos on disk for Bot/DSH inspection
// and tracks whether each photo has already been consumed by an AI turn.
type botPhotoStore struct {
	mu       sync.RWMutex
	dir      string
	maxItems int
	order    []string
	byID     map[string]*botPhotoRecord
	dataByID map[string][]byte
}

func newBotPhotoStore(dir string) *botPhotoStore {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		cleanDir = filepath.Join(".", "cache", "bot_photos")
	}
	if abs, err := filepath.Abs(cleanDir); err == nil {
		cleanDir = abs
	}
	return &botPhotoStore{
		dir:      cleanDir,
		maxItems: maxBotStoredPhotos,
		byID:     make(map[string]*botPhotoRecord),
		dataByID: make(map[string][]byte),
	}
}

func sanitizePhotoID(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		out = fmt.Sprintf("photo-%d", time.Now().UnixNano())
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func (s *botPhotoStore) Save(rec botPhotoRecord, jpegBytes []byte) (botPhotoRecord, error) {
	if len(jpegBytes) == 0 {
		return botPhotoRecord{}, fmt.Errorf("empty photo bytes")
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return botPhotoRecord{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	id := sanitizePhotoID(rec.ID)
	if _, exists := s.byID[id]; exists {
		id = fmt.Sprintf("%s-%d", id, time.Now().UnixNano()%100000)
	}
	filePath := filepath.Join(s.dir, id+".jpg")
	if err := os.WriteFile(filePath, jpegBytes, 0o644); err != nil {
		return botPhotoRecord{}, err
	}

	rec.ID = id
	if strings.TrimSpace(rec.MimeType) == "" {
		rec.MimeType = "image/jpeg"
	}
	rec.Bytes = len(jpegBytes)
	rec.FilePath = filePath
	rec.DownloadURL = "/api/v1/bot/photos/" + id
	if rec.Timestamp == 0 {
		rec.Timestamp = time.Now().UnixMilli()
	}

	cpBytes := append([]byte(nil), jpegBytes...)
	cpRec := rec
	s.order = append(s.order, id)
	s.byID[id] = &cpRec
	s.dataByID[id] = cpBytes

	for len(s.order) > s.maxItems {
		oldest := s.order[0]
		s.order = s.order[1:]
		if oldRec, ok := s.byID[oldest]; ok && oldRec.FilePath != "" {
			_ = os.Remove(oldRec.FilePath)
		}
		delete(s.byID, oldest)
		delete(s.dataByID, oldest)
	}

	return rec, nil
}

func (s *botPhotoStore) List(unconsumedOnly bool, roomID *uint32, limit int) []botPhotoRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if limit <= 0 || limit > s.maxItems {
		limit = s.maxItems
	}
	out := make([]botPhotoRecord, 0, len(s.order))
	for _, id := range s.order {
		rec, ok := s.byID[id]
		if !ok {
			continue
		}
		if unconsumedOnly && rec.Consumed {
			continue
		}
		if roomID != nil && rec.RoomID != *roomID {
			continue
		}
		out = append(out, *rec)
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func (s *botPhotoStore) Get(id string) (botPhotoRecord, []byte, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.byID[strings.TrimSpace(id)]
	if !ok {
		return botPhotoRecord{}, nil, false
	}
	data := s.dataByID[rec.ID]
	return *rec, append([]byte(nil), data...), len(data) > 0
}

func (s *botPhotoStore) Ack(ids []string) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	acked := 0
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if rec, ok := s.byID[id]; ok && !rec.Consumed {
			rec.Consumed = true
			acked++
		}
	}
	return acked
}
