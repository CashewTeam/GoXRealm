package protocol

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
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

// XRWorldMode selects plane or mesh representation when WorldType == WorldTypeXR.
type XRWorldMode string

const (
	XRModePlane XRWorldMode = "plane"
	XRModeMesh  XRWorldMode = "mesh"
)

const (
	RoomWorldActionSetType     = "set_type"
	RoomWorldActionTakeover    = "takeover"
	RoomWorldActionRelease     = "release"
	RoomWorldActionResetOrigin = "reset_origin"
	RoomWorldActionSetXRMode   = "set_xr_mode"
)

const (
	MaxXRPlanesPerRoom        = 256
	MaxXRPlaneVertices        = 512
	MaxXRMeshChunksPerRoom    = 256
	MaxXRMeshVerticesPerChunk = 8192
	MaxXRMeshIndicesPerChunk  = 49152
	XRMeshBinaryHeaderBytes   = 7
	XRMeshFlagHasSemantics    = uint8(0x01)
	XRMeshFlagZlib            = uint8(0x02)
	MaxXRWorldSyncBatchBytes  = 256 * 1024
)

// XRSemanticNames maps uint8 vertex semantic IDs (0..24) to PICO SemanticLabelType names.
var XRSemanticNames = [25]string{
	"UNKNOWN",
	"FLOOR",
	"CEILING",
	"WALL",
	"DOOR",
	"WINDOW",
	"OPENING",
	"TABLE",
	"SOFA",
	"CHAIR",
	"HUMAN",
	"BEAM",
	"COLUMN",
	"CURTAIN",
	"CABINET",
	"BED",
	"PLANT",
	"SCREEN",
	"VIRTUAL_WALL",
	"REFRIGERATOR",
	"WASHING_MACHINE",
	"AIR_CONDITIONER",
	"LAMP",
	"WALL_ART",
	"STAIRWAY",
}

var xrSemanticNameToID = func() map[string]uint8 {
	m := make(map[string]uint8, len(XRSemanticNames))
	for i, name := range XRSemanticNames {
		m[name] = uint8(i)
	}
	return m
}()

// XRSemanticCode returns the canonical PICO SemanticLabelType name for id (UNKNOWN if out of range).
func XRSemanticCode(id uint8) string {
	if int(id) < len(XRSemanticNames) {
		return XRSemanticNames[id]
	}
	return "UNKNOWN"
}

// XRSemanticID returns the compact uint8 semantic ID for a SemanticLabelType name (0 for UNKNOWN).
func XRSemanticID(name string) uint8 {
	if id, ok := xrSemanticNameToID[strings.ToUpper(strings.TrimSpace(name))]; ok {
		return id
	}
	return 0
}

// NormalizeXRWorldMode normalizes an XRWorldMode value, defaulting to XRModePlane.
func NormalizeXRWorldMode(v XRWorldMode) XRWorldMode {
	if strings.EqualFold(strings.TrimSpace(string(v)), string(XRModeMesh)) {
		return XRModeMesh
	}
	return XRModePlane
}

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

// EncodeXRMeshPayload packs millimeter-quantized local vertices, triangle indices, and optional
// per-vertex semantic IDs into a little-endian Base64 binary payload.
func EncodeXRMeshPayload(verticesMm []int16, indices []uint16, semantics []uint8) (string, error) {
	if len(verticesMm) == 0 || len(verticesMm)%3 != 0 {
		return "", errors.New("verticesMm length must be a non-zero multiple of 3")
	}
	vertexCount := len(verticesMm) / 3
	if vertexCount > MaxXRMeshVerticesPerChunk {
		return "", fmt.Errorf("vertexCount %d exceeds limit %d", vertexCount, MaxXRMeshVerticesPerChunk)
	}
	indexCount := len(indices)
	if indexCount < 3 || indexCount%3 != 0 || indexCount > MaxXRMeshIndicesPerChunk {
		return "", fmt.Errorf("invalid indexCount %d", indexCount)
	}
	for _, idx := range indices {
		if int(idx) >= vertexCount {
			return "", fmt.Errorf("index %d out of bounds for %d vertices", idx, vertexCount)
		}
	}

	var flags uint8
	if len(semantics) > 0 {
		if len(semantics) != vertexCount {
			return "", fmt.Errorf("semantics length %d != vertexCount %d", len(semantics), vertexCount)
		}
		flags |= XRMeshFlagHasSemantics
	}

	rawBodyLen := vertexCount*6 + indexCount*2 + len(semantics)
	rawBody := make([]byte, rawBodyLen)
	off := 0
	for _, v := range verticesMm {
		binary.LittleEndian.PutUint16(rawBody[off:off+2], uint16(v))
		off += 2
	}
	for _, idx := range indices {
		binary.LittleEndian.PutUint16(rawBody[off:off+2], idx)
		off += 2
	}
	if len(semantics) > 0 {
		copy(rawBody[off:], semantics)
	}

	var compBuf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&compBuf, zlib.DefaultCompression)
	if err == nil {
		if _, werr := zw.Write(rawBody); werr == nil && zw.Close() == nil && compBuf.Len() < len(rawBody) {
			flags |= XRMeshFlagZlib
			rawBody = compBuf.Bytes()
		}
	}

	buf := make([]byte, XRMeshBinaryHeaderBytes+len(rawBody))
	binary.LittleEndian.PutUint16(buf[0:2], uint16(vertexCount))
	binary.LittleEndian.PutUint32(buf[2:6], uint32(indexCount))
	buf[6] = flags
	copy(buf[XRMeshBinaryHeaderBytes:], rawBody)
	return base64.StdEncoding.EncodeToString(buf), nil
}

// DecodeXRMeshPayload unpacks and validates a Base64 little-endian XR mesh chunk payload.
func DecodeXRMeshPayload(payloadB64 string) ([]int16, []uint16, []uint8, error) {
	trimmed := strings.TrimSpace(payloadB64)
	if trimmed == "" {
		return nil, nil, nil, errors.New("empty payload")
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("invalid base64 payload: %w", err)
	}
	if len(raw) < XRMeshBinaryHeaderBytes {
		return nil, nil, nil, errors.New("payload shorter than binary header")
	}

	vertexCount := int(binary.LittleEndian.Uint16(raw[0:2]))
	indexCount := int(binary.LittleEndian.Uint32(raw[2:6]))
	flags := raw[6]

	if vertexCount <= 0 || vertexCount > MaxXRMeshVerticesPerChunk {
		return nil, nil, nil, fmt.Errorf("invalid vertexCount %d", vertexCount)
	}
	if indexCount < 3 || indexCount%3 != 0 || indexCount > MaxXRMeshIndicesPerChunk {
		return nil, nil, nil, fmt.Errorf("invalid indexCount %d", indexCount)
	}

	hasSemantics := (flags & XRMeshFlagHasSemantics) != 0
	isZlib := (flags & XRMeshFlagZlib) != 0
	expectedBodyLen := vertexCount*6 + indexCount*2
	if hasSemantics {
		expectedBodyLen += vertexCount
	}

	var body []byte
	if isZlib {
		zr, zerr := zlib.NewReader(bytes.NewReader(raw[XRMeshBinaryHeaderBytes:]))
		if zerr != nil {
			return nil, nil, nil, fmt.Errorf("invalid zlib header: %w", zerr)
		}
		decompressed, rerr := io.ReadAll(io.LimitReader(zr, int64(expectedBodyLen)+1))
		cerr := zr.Close()
		if rerr != nil {
			return nil, nil, nil, fmt.Errorf("zlib decompress failed: %w", rerr)
		}
		if cerr != nil {
			return nil, nil, nil, fmt.Errorf("zlib checksum failed: %w", cerr)
		}
		if len(decompressed) != expectedBodyLen {
			return nil, nil, nil, fmt.Errorf("decompressed body length %d != expected %d", len(decompressed), expectedBodyLen)
		}
		body = decompressed
	} else {
		expectedLen := XRMeshBinaryHeaderBytes + expectedBodyLen
		if len(raw) != expectedLen {
			return nil, nil, nil, fmt.Errorf("payload length %d != expected %d", len(raw), expectedLen)
		}
		body = raw[XRMeshBinaryHeaderBytes:]
	}

	off := 0
	verticesMm := make([]int16, vertexCount*3)
	for i := range verticesMm {
		verticesMm[i] = int16(binary.LittleEndian.Uint16(body[off : off+2]))
		off += 2
	}

	indices := make([]uint16, indexCount)
	for i := range indices {
		idx := binary.LittleEndian.Uint16(body[off : off+2])
		if int(idx) >= vertexCount {
			return nil, nil, nil, fmt.Errorf("index %d out of bounds for %d vertices", idx, vertexCount)
		}
		indices[i] = idx
		off += 2
	}

	var semantics []uint8
	if hasSemantics {
		semantics = make([]uint8, vertexCount)
		copy(semantics, body[off:off+vertexCount])
	}
	return verticesMm, indices, semantics, nil
}

// SanitizeXRMeshChunk validates chunk ID and compact binary geometry payload.
func SanitizeXRMeshChunk(chunk XRMeshChunkData) (XRMeshChunkData, bool) {
	chunk.ID = strings.TrimSpace(chunk.ID)
	if chunk.ID == "" {
		return XRMeshChunkData{}, false
	}
	chunk.PayloadB64 = strings.TrimSpace(chunk.PayloadB64)
	if _, _, _, err := DecodeXRMeshPayload(chunk.PayloadB64); err != nil {
		return XRMeshChunkData{}, false
	}
	return chunk, true
}

func buildSyncBatches[T any](
	items []T,
	getID func(T) string,
	makeBatch func(reset bool, slice []T) XRWorldSyncData,
	emptyBatch XRWorldSyncData,
	maxBatchBytes int,
) []XRWorldSyncData {
	if maxBatchBytes <= 0 {
		maxBatchBytes = MaxXRWorldSyncBatchBytes
	}
	if len(items) == 0 {
		return []XRWorldSyncData{emptyBatch}
	}

	sorted := make([]T, len(items))
	copy(sorted, items)
	sort.Slice(sorted, func(i, j int) bool {
		return getID(sorted[i]) < getID(sorted[j])
	})

	batches := make([]XRWorldSyncData, 0, 1)
	cur := make([]T, 0, len(sorted))

	for _, item := range sorted {
		candidate := append(cur, item)
		isReset := len(batches) == 0
		if len(cur) > 0 {
			raw, err := MarshalEnvelope(TypeXRWorldSync, 0, makeBatch(isReset, candidate))
			if err == nil && len(raw) > maxBatchBytes {
				flushed := make([]T, len(cur))
				copy(flushed, cur)
				batches = append(batches, makeBatch(isReset, flushed))
				cur = []T{item}
				continue
			}
		}
		cur = candidate
	}

	if len(cur) > 0 {
		flushed := make([]T, len(cur))
		copy(flushed, cur)
		batches = append(batches, makeBatch(len(batches) == 0, flushed))
	}
	return batches
}

// BuildXRWorldSyncBatches splits planes into envelope batches within maxBatchBytes.
// Batch 0 carries Reset=true and subsequent batches carry Reset=false.
func BuildXRWorldSyncBatches(roomID uint32, revision uint64, planes []XRPlaneData, maxBatchBytes int) []XRWorldSyncData {
	return buildSyncBatches(
		planes,
		func(p XRPlaneData) string { return p.ID },
		func(reset bool, slice []XRPlaneData) XRWorldSyncData {
			return XRWorldSyncData{
				RoomID:   roomID,
				Revision: revision,
				XRMode:   XRModePlane,
				Reset:    reset,
				Upserts:  slice,
			}
		},
		XRWorldSyncData{
			RoomID:   roomID,
			Revision: revision,
			XRMode:   XRModePlane,
			Reset:    true,
		},
		maxBatchBytes,
	)
}

// BuildXRMeshSyncBatches splits XR mesh chunks into envelope batches within maxBatchBytes.
func BuildXRMeshSyncBatches(roomID uint32, revision uint64, chunks []XRMeshChunkData, maxBatchBytes int) []XRWorldSyncData {
	return buildSyncBatches(
		chunks,
		func(c XRMeshChunkData) string { return c.ID },
		func(reset bool, slice []XRMeshChunkData) XRWorldSyncData {
			return XRWorldSyncData{
				RoomID:      roomID,
				Revision:    revision,
				XRMode:      XRModeMesh,
				Reset:       reset,
				MeshUpserts: slice,
			}
		},
		XRWorldSyncData{
			RoomID:   roomID,
			Revision: revision,
			XRMode:   XRModeMesh,
			Reset:    true,
		},
		maxBatchBytes,
	)
}
