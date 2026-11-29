package protocol

import "testing"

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
