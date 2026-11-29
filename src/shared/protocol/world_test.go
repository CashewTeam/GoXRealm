package protocol

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func TestRoomWorldTypeNormalizeAndString(t *testing.T) {
	if got := NormalizeRoomWorldType(WorldTypeDefault); got != WorldTypeDefault || got.String() != "Default" {
		t.Fatalf("unexpected default world type: %v %q", got, got.String())
	}
	if got := NormalizeRoomWorldType(WorldTypeXR); got != WorldTypeXR || got.String() != "XR" {
		t.Fatalf("unexpected xr world type: %v %q", got, got.String())
	}
	if got := NormalizeRoomWorldType(WorldTypeUSD); got != WorldTypeUSD || got.String() != "USD" {
		t.Fatalf("unexpected usd world type: %v %q", got, got.String())
	}
	if got := NormalizeRoomWorldType(RoomWorldType(99)); got != WorldTypeDefault {
		t.Fatalf("expected unknown world type to clamp to Default, got %v", got)
	}
}

func TestSanitizeXRPlane(t *testing.T) {
	if _, ok := SanitizeXRPlane(XRPlaneData{ID: "   "}); ok {
		t.Fatalf("expected empty plane id to be rejected")
	}

	// Malformed indices -> falls back cleanly by clearing vertices/indices.
	badIdx, ok := SanitizeXRPlane(XRPlaneData{
		ID:       " p1 ",
		Vertices: []float32{0, 0, 0, 1, 0, 0, 0, 0, 1},
		Indices:  []uint32{0, 1, 5},
	})
	if !ok || badIdx.ID != "p1" || badIdx.Vertices != nil || badIdx.Indices != nil {
		t.Fatalf("expected out-of-range index to clear mesh arrays, got %+v", badIdx)
	}

	// Oversized vertex list -> cleared.
	tooManyVerts := make([]float32, (MaxXRPlaneVertices+1)*3)
	oversized, ok := SanitizeXRPlane(XRPlaneData{
		ID:       "big",
		Vertices: tooManyVerts,
		Indices:  []uint32{0, 1, 2},
	})
	if !ok || oversized.Vertices != nil || oversized.Indices != nil {
		t.Fatalf("expected oversized vertex buffer to clear mesh arrays, got len=%d", len(oversized.Vertices))
	}

	// Valid mesh is deep-copied.
	srcVerts := []float32{0, 0, 0, 1, 0, 0, 0, 0, 1}
	srcIdx := []uint32{0, 1, 2}
	cleaned, ok := SanitizeXRPlane(XRPlaneData{
		ID:          "floor-1",
		Semantics:   " FLOOR ",
		Orientation: 1,
		Size:        [2]float32{3.2, 2.8},
		Vertices:    srcVerts,
		Indices:     srcIdx,
	})
	if !ok {
		t.Fatalf("expected valid plane to pass")
	}
	srcVerts[0] = 99
	srcIdx[0] = 2
	if cleaned.Semantics != "FLOOR" || cleaned.Vertices[0] != 0 || cleaned.Indices[0] != 0 {
		t.Fatalf("expected deep copy and trimmed semantics, got %+v", cleaned)
	}
}

func TestBuildXRWorldSyncBatches(t *testing.T) {
	empty := BuildXRWorldSyncBatches(3, 9, nil, 512)
	if len(empty) != 1 || !empty[0].Reset || empty[0].RoomID != 3 || empty[0].Revision != 9 || len(empty[0].Upserts) != 0 {
		t.Fatalf("unexpected empty batch: %+v", empty)
	}

	planes := []XRPlaneData{
		{ID: "p3", Semantics: "WALL", Vertices: make([]float32, 30), Indices: []uint32{0, 1, 2}},
		{ID: "p1", Semantics: "FLOOR", Vertices: make([]float32, 30), Indices: []uint32{0, 1, 2}},
		{ID: "p2", Semantics: "TABLE", Vertices: make([]float32, 30), Indices: []uint32{0, 1, 2}},
	}
	batches := BuildXRWorldSyncBatches(7, 42, planes, 450)
	if len(batches) < 2 {
		t.Fatalf("expected multiple batches for tight limit, got %d", len(batches))
	}

	seen := make(map[string]bool)
	for i, b := range batches {
		if b.RoomID != 7 || b.Revision != 42 {
			t.Fatalf("batch %d metadata mismatch: %+v", i, b)
		}
		if i == 0 && !b.Reset {
			t.Fatalf("expected batch 0 Reset=true")
		}
		if i > 0 && b.Reset {
			t.Fatalf("expected batch %d Reset=false", i)
		}
		for _, p := range b.Upserts {
			seen[p.ID] = true
		}
	}
	if len(seen) != 3 || !seen["p1"] || !seen["p2"] || !seen["p3"] {
		t.Fatalf("expected all planes across batches, got %v", seen)
	}
}

func TestXRSemanticTableAndNormalizeXRWorldMode(t *testing.T) {
	if NormalizeXRWorldMode("") != XRModePlane || NormalizeXRWorldMode("PLANE") != XRModePlane {
		t.Fatalf("expected default/plane mode to normalize to %q", XRModePlane)
	}
	if NormalizeXRWorldMode(" MeSh ") != XRModeMesh {
		t.Fatalf("expected mesh mode to normalize to %q", XRModeMesh)
	}
	if XRSemanticID("stairway") != 24 || XRSemanticCode(24) != "STAIRWAY" {
		t.Fatalf("unexpected stairway semantic mapping")
	}
	if XRSemanticID("NOT_A_SEMANTIC") != 0 || XRSemanticCode(255) != "UNKNOWN" {
		t.Fatalf("expected unknown semantic fallback")
	}
}

func TestXRMeshPayloadEncodeDecodeAndSanitize(t *testing.T) {
	vertsMm := []int16{0, 0, 0, 1000, 0, 0, 0, 1500, 0, -500, 200, 300}
	indices := []uint16{0, 1, 2, 0, 2, 3}
	semantics := []uint8{XRSemanticID("WALL"), XRSemanticID("WALL"), XRSemanticID("WINDOW"), XRSemanticID("DOOR")}

	encoded, err := EncodeXRMeshPayload(vertsMm, indices, semantics)
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}
	gotVerts, gotIdx, gotSem, err := DecodeXRMeshPayload(encoded)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if len(gotVerts) != len(vertsMm) || len(gotIdx) != len(indices) || len(gotSem) != len(semantics) {
		t.Fatalf("round-trip length mismatch")
	}
	for i := range vertsMm {
		if gotVerts[i] != vertsMm[i] {
			t.Fatalf("vertex[%d]=%d != %d", i, gotVerts[i], vertsMm[i])
		}
	}
	for i := range indices {
		if gotIdx[i] != indices[i] {
			t.Fatalf("index[%d]=%d != %d", i, gotIdx[i], indices[i])
		}
	}
	for i := range semantics {
		if gotSem[i] != semantics[i] {
			t.Fatalf("sem[%d]=%d != %d", i, gotSem[i], semantics[i])
		}
	}

	// Without semantics flag
	encodedNoSem, err := EncodeXRMeshPayload(vertsMm[:9], indices[:3], nil)
	if err != nil {
		t.Fatalf("encode without semantics failed: %v", err)
	}
	_, _, decNoSem, err := DecodeXRMeshPayload(encodedNoSem)
	if err != nil || decNoSem != nil {
		t.Fatalf("expected nil semantics slice when flag absent, err=%v len=%d", err, len(decNoSem))
	}

	// Out-of-range index & oversized vertexCount crafted payload rejection
	badBuf := make([]byte, XRMeshBinaryHeaderBytes+3*6+3*2)
	binary.LittleEndian.PutUint16(badBuf[0:2], 3)
	binary.LittleEndian.PutUint32(badBuf[2:6], 3)
	binary.LittleEndian.PutUint16(badBuf[XRMeshBinaryHeaderBytes+3*6+4:XRMeshBinaryHeaderBytes+3*6+6], 9)
	if _, ok := SanitizeXRMeshChunk(XRMeshChunkData{ID: "bad-idx", PayloadB64: base64.StdEncoding.EncodeToString(badBuf)}); ok {
		t.Fatalf("expected out-of-range index payload to be rejected")
	}

	oversizeHeader := make([]byte, XRMeshBinaryHeaderBytes)
	binary.LittleEndian.PutUint16(oversizeHeader[0:2], uint16(MaxXRMeshVerticesPerChunk+1))
	binary.LittleEndian.PutUint32(oversizeHeader[2:6], 3)
	if _, ok := SanitizeXRMeshChunk(XRMeshChunkData{ID: "too-big", PayloadB64: base64.StdEncoding.EncodeToString(oversizeHeader)}); ok {
		t.Fatalf("expected oversized vertexCount payload to be rejected")
	}

	if _, ok := SanitizeXRMeshChunk(XRMeshChunkData{ID: "   ", PayloadB64: encoded}); ok {
		t.Fatalf("expected blank mesh chunk id to be rejected")
	}
}

func TestXRMeshPayloadZlibCompressionAndCompatibility(t *testing.T) {
	const vertCount = 200
	vertsMm := make([]int16, vertCount*3)
	semantics := make([]uint8, vertCount)
	wallID := XRSemanticID("WALL")
	floorID := XRSemanticID("FLOOR")
	for i := 0; i < vertCount; i++ {
		vertsMm[i*3] = int16((i % 20) * 50)
		vertsMm[i*3+1] = int16((i / 20) * 50)
		vertsMm[i*3+2] = 0
		if i < vertCount/2 {
			semantics[i] = wallID
		} else {
			semantics[i] = floorID
		}
	}
	indices := make([]uint16, 180)
	for i := 0; i < 60; i++ {
		base := uint16(i * 3)
		indices[i*3] = base
		indices[i*3+1] = base + 1
		indices[i*3+2] = base + 2
	}

	encoded, err := EncodeXRMeshPayload(vertsMm, indices, semantics)
	if err != nil {
		t.Fatalf("encode zlib failed: %v", err)
	}
	rawBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("base64 decode failed: %v", err)
	}
	if rawBytes[6]&XRMeshFlagZlib == 0 {
		t.Fatalf("expected XRMeshFlagZlib to be set, flags=0x%02x", rawBytes[6])
	}
	uncompressedLen := XRMeshBinaryHeaderBytes + vertCount*6 + len(indices)*2 + len(semantics)
	if len(rawBytes) >= uncompressedLen/2 {
		t.Fatalf("expected >50%% reduction, compressed=%d uncompressed=%d", len(rawBytes), uncompressedLen)
	}

	gotVerts, gotIdx, gotSem, err := DecodeXRMeshPayload(encoded)
	if err != nil {
		t.Fatalf("decode zlib failed: %v", err)
	}
	if len(gotVerts) != len(vertsMm) || len(gotIdx) != len(indices) || len(gotSem) != len(semantics) {
		t.Fatalf("round-trip length mismatch")
	}
	for i := range vertsMm {
		if gotVerts[i] != vertsMm[i] {
			t.Fatalf("vertex[%d]=%d != %d", i, gotVerts[i], vertsMm[i])
		}
	}
	for i := range indices {
		if gotIdx[i] != indices[i] {
			t.Fatalf("index[%d]=%d != %d", i, gotIdx[i], indices[i])
		}
	}
	for i := range semantics {
		if gotSem[i] != semantics[i] {
			t.Fatalf("sem[%d]=%d != %d", i, gotSem[i], semantics[i])
		}
	}

	// Uncompressed payload without XRMeshFlagZlib still decodes cleanly.
	rawUncompressed := make([]byte, XRMeshBinaryHeaderBytes+3*6+3*2+3)
	binary.LittleEndian.PutUint16(rawUncompressed[0:2], 3)
	binary.LittleEndian.PutUint32(rawUncompressed[2:6], 3)
	rawUncompressed[6] = XRMeshFlagHasSemantics
	binary.LittleEndian.PutUint16(rawUncompressed[XRMeshBinaryHeaderBytes+18+2:XRMeshBinaryHeaderBytes+18+4], 1)
	binary.LittleEndian.PutUint16(rawUncompressed[XRMeshBinaryHeaderBytes+18+4:XRMeshBinaryHeaderBytes+18+6], 2)
	rawUncompressed[XRMeshBinaryHeaderBytes+24] = wallID
	rawUncompressed[XRMeshBinaryHeaderBytes+25] = wallID
	rawUncompressed[XRMeshBinaryHeaderBytes+26] = wallID
	if _, _, uSem, err := DecodeXRMeshPayload(base64.StdEncoding.EncodeToString(rawUncompressed)); err != nil || len(uSem) != 3 {
		t.Fatalf("uncompressed legacy decode failed: err=%v len=%d", err, len(uSem))
	}

	// Corrupted zlib payload is rejected.
	corrupted := append([]byte(nil), rawBytes...)
	corrupted[len(corrupted)-1] ^= 0xFF
	if _, _, _, err := DecodeXRMeshPayload(base64.StdEncoding.EncodeToString(corrupted)); err == nil {
		t.Fatalf("expected corrupted zlib payload to fail")
	}
}

func TestBuildXRMeshSyncBatches(t *testing.T) {
	p1, err := EncodeXRMeshPayload([]int16{0, 0, 0, 100, 0, 0, 0, 100, 0}, []uint16{0, 1, 2}, []uint8{1, 1, 1})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	chunks := []XRMeshChunkData{
		{ID: "m3", Bounds: [3]float32{1, 1, 1}, PayloadB64: p1},
		{ID: "m1", Bounds: [3]float32{2, 2, 2}, PayloadB64: p1},
		{ID: "m2", Bounds: [3]float32{1, 2, 1}, PayloadB64: p1},
	}
	batches := BuildXRMeshSyncBatches(5, 11, chunks, 240)
	if len(batches) < 2 {
		t.Fatalf("expected multiple mesh batches under tight limit, got %d", len(batches))
	}
	seen := make(map[string]bool)
	for i, b := range batches {
		if b.XRMode != XRModeMesh || b.RoomID != 5 || b.Revision != 11 {
			t.Fatalf("batch %d metadata mismatch: %+v", i, b)
		}
		if (i == 0 && !b.Reset) || (i > 0 && b.Reset) {
			t.Fatalf("unexpected Reset=%v at batch %d", b.Reset, i)
		}
		for _, c := range b.MeshUpserts {
			seen[c.ID] = true
		}
	}
	if len(seen) != 3 || !seen["m1"] || !seen["m2"] || !seen["m3"] {
		t.Fatalf("expected all 3 chunks across batches, got %v", seen)
	}
}
