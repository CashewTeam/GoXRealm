package protocol

import (
	"sort"
	"strings"
)

// RoomWorldType controls the physical/virtual scene backing a room.
type RoomWorldType uint8

const (
	WorldTypeDefault RoomWorldType = 0
	WorldTypeXR      RoomWorldType = 1
	WorldTypeUSD     RoomWorldType = 2
)

const (
	RoomWorldActionSetType     = "set_type"
	RoomWorldActionTakeover    = "takeover"
	RoomWorldActionRelease     = "release"
	RoomWorldActionResetOrigin = "reset_origin"
)

const (
	MaxXRPlanesPerRoom       = 256
	MaxXRPlaneVertices       = 512
	MaxXRWorldSyncBatchBytes = 256 * 1024
)

// NormalizeRoomWorldType clamps unknown values to WorldTypeDefault (0).
func NormalizeRoomWorldType(v RoomWorldType) RoomWorldType {
	switch v {
	case WorldTypeXR:
		return WorldTypeXR
	case WorldTypeUSD:
		return WorldTypeUSD
	default:
		return WorldTypeDefault
	}
}

func (w RoomWorldType) String() string {
	switch NormalizeRoomWorldType(w) {
	case WorldTypeXR:
		return "XR"
	case WorldTypeUSD:
		return "USD"
	default:
		return "Default"
	}
}

// SanitizeXRPlane trims IDs, deep-copies mesh arrays, and drops malformed or oversized meshes
// so recipients safely fall back to bounding-box dimensions.
func SanitizeXRPlane(p XRPlaneData) (XRPlaneData, bool) {
	p.ID = strings.TrimSpace(p.ID)
	if p.ID == "" {
		return XRPlaneData{}, false
	}
	p.Semantics = strings.TrimSpace(p.Semantics)

	if len(p.Vertices) == 0 || len(p.Indices) == 0 {
		p.Vertices = nil
		p.Indices = nil
		return p, true
	}
	if len(p.Vertices)%3 != 0 || len(p.Indices)%3 != 0 {
		p.Vertices = nil
		p.Indices = nil
		return p, true
	}
	vertexCount := len(p.Vertices) / 3
	if vertexCount > MaxXRPlaneVertices {
		p.Vertices = nil
		p.Indices = nil
		return p, true
	}
	for _, idx := range p.Indices {
		if int(idx) >= vertexCount {
			p.Vertices = nil
			p.Indices = nil
			return p, true
		}
	}

	vertsCopy := make([]float32, len(p.Vertices))
	copy(vertsCopy, p.Vertices)
	idxCopy := make([]uint32, len(p.Indices))
	copy(idxCopy, p.Indices)
	p.Vertices = vertsCopy
	p.Indices = idxCopy
	return p, true
}

// BuildXRWorldSyncBatches splits planes into envelope batches within maxBatchBytes.
// Batch 0 carries Reset=true and subsequent batches carry Reset=false.
func BuildXRWorldSyncBatches(roomID uint32, revision uint64, planes []XRPlaneData, maxBatchBytes int) []XRWorldSyncData {
	if maxBatchBytes <= 0 {
		maxBatchBytes = MaxXRWorldSyncBatchBytes
	}
	if len(planes) == 0 {
		return []XRWorldSyncData{{
			RoomID:   roomID,
			Revision: revision,
			Reset:    true,
		}}
	}

	sorted := make([]XRPlaneData, len(planes))
	copy(sorted, planes)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ID < sorted[j].ID
	})

	batches := make([]XRWorldSyncData, 0, 1)
	cur := make([]XRPlaneData, 0, len(sorted))

	for _, plane := range sorted {
		candidate := append(cur, plane)
		isReset := len(batches) == 0
		if len(cur) > 0 {
			raw, err := MarshalEnvelope(TypeXRWorldSync, 0, XRWorldSyncData{
				RoomID:   roomID,
				Revision: revision,
				Reset:    isReset,
				Upserts:  candidate,
			})
			if err == nil && len(raw) > maxBatchBytes {
				flushed := make([]XRPlaneData, len(cur))
				copy(flushed, cur)
				batches = append(batches, XRWorldSyncData{
					RoomID:   roomID,
					Revision: revision,
					Reset:    isReset,
					Upserts:  flushed,
				})
				cur = []XRPlaneData{plane}
				continue
			}
		}
		cur = candidate
	}

	if len(cur) > 0 {
		flushed := make([]XRPlaneData, len(cur))
		copy(flushed, cur)
		batches = append(batches, XRWorldSyncData{
			RoomID:   roomID,
			Revision: revision,
			Reset:    len(batches) == 0,
			Upserts:  flushed,
		})
	}
	return batches
}
