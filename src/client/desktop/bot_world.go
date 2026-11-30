package desktop

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"vrmlanserver/src/shared/protocol"
)

const (
	defaultXRSemanticMinAreaM2 = 0.25
	maxCellSpanPerAxis         = 24
	defaultBotNearbyRadiusM    = 3.5
	defaultSpeakerNearbyRadius = 2.5
	defaultWorldQueryMaxObj    = 40
	maxWorldQueryObj           = 200
)

type botAABB struct {
	Min [3]float32 `json:"min"`
	Max [3]float32 `json:"max"`
}

type botSemanticObject struct {
	ID            string     `json:"id"`
	SemanticID    uint8      `json:"semanticId"`
	Semantic      string     `json:"semantic"`
	SemanticZh    string     `json:"semanticZh"`
	SurfaceType   string     `json:"surfaceType"`
	Center        [3]float32 `json:"center"`
	BoundsMin     [3]float32 `json:"boundsMin"`
	BoundsMax     [3]float32 `json:"boundsMax"`
	Size          [3]float32 `json:"size"`
	Normal        [3]float32 `json:"normal"`
	AreaM2        float64    `json:"areaM2"`
	TriangleCount int        `json:"triangleCount"`

	// Query-relative fields (populated per query)
	Distance       float64  `json:"distance"`
	CenterDistance float64  `json:"centerDistance"`
	BearingDeg     *float64 `json:"bearingDeg,omitempty"`
	Direction      string   `json:"direction,omitempty"`
}

type botWorldReference struct {
	Origin     string     `json:"origin"`
	Pos        [3]float32 `json:"pos"`
	Yaw        *float64   `json:"yaw,omitempty"`
	PlayerID   uint32     `json:"playerId,omitempty"`
	PlayerName string     `json:"playerName,omitempty"`
}

type botWorldSemanticsQuery struct {
	Origin            string
	RefPos            [3]float32
	RefYaw            float64
	HasYaw            bool
	RefPlayerID       uint32
	RefPlayerName     string
	Radius            float64
	Semantics         []string
	IncludeStructural bool
	MaxObjects        int
}

type botWorldSemanticsResult struct {
	RoomID             uint32              `json:"roomId"`
	WorldType          protocol.RoomWorldType `json:"worldType"`
	WorldTypeName      string              `json:"worldTypeName"`
	WorldOwnerPlayerID uint32              `json:"worldOwnerPlayerId,omitempty"`
	WorldOwnerName     string              `json:"worldOwnerName,omitempty"`
	Revision           uint64              `json:"revision"`
	UpdatedAt          int64               `json:"updatedAt,omitempty"`
	ChunkCount         int                 `json:"chunkCount"`
	TotalObjectCount   int                 `json:"totalObjectCount"`
	ReturnedCount      int                 `json:"returnedCount"`
	RoomBounds         *botAABB            `json:"roomBounds,omitempty"`
	FloorY             *float32            `json:"floorY,omitempty"`
	CeilingY           *float32            `json:"ceilingY,omitempty"`
	SemanticCounts     map[string]int      `json:"semanticCounts"`
	Reference          *botWorldReference  `json:"reference,omitempty"`
	Objects            []botSemanticObject `json:"objects"`
}

type botNearbySemanticItem struct {
	ID         string     `json:"id"`
	Semantic   string     `json:"semantic"`
	SemanticZh string     `json:"semanticZh"`
	Distance   float64    `json:"distance"`
	BearingDeg *float64   `json:"bearingDeg,omitempty"`
	Direction  string     `json:"direction,omitempty"`
	Center     [3]float32 `json:"center"`
	Size       [3]float32 `json:"size"`
	AreaM2     float64    `json:"areaM2"`
}

type botNearbyWorldContext struct {
	WorldType        protocol.RoomWorldType  `json:"worldType"`
	WorldTypeName    string                  `json:"worldTypeName"`
	RoomID           uint32                  `json:"roomId"`
	Revision         uint64                  `json:"revision"`
	ChunkCount       int                     `json:"chunkCount"`
	TotalObjectCount int                     `json:"totalObjectCount"`
	RadiusM          float64                 `json:"radiusM"`
	FloorY           *float32                `json:"floorY,omitempty"`
	CeilingY         *float32                `json:"ceilingY,omitempty"`
	AroundSelf       []botNearbySemanticItem `json:"aroundSelf,omitempty"`
	SpeakerName      string                  `json:"speakerName,omitempty"`
	SpeakerPos       *[3]float32             `json:"speakerPos,omitempty"`
	AroundSpeaker    []botNearbySemanticItem `json:"aroundSpeaker,omitempty"`
	SummaryText      string                  `json:"summaryText"`
}

type botWorldSummary struct {
	WorldType          protocol.RoomWorldType `json:"worldType"`
	WorldTypeName      string                 `json:"worldTypeName"`
	WorldOwnerPlayerID uint32                 `json:"worldOwnerPlayerId,omitempty"`
	WorldOwnerName     string                 `json:"worldOwnerName,omitempty"`
	Revision           uint64                 `json:"revision"`
	UpdatedAt          int64                  `json:"updatedAt,omitempty"`
	ChunkCount         int                    `json:"chunkCount"`
	ObjectCount        int                    `json:"objectCount"`
	RoomBounds         *botAABB               `json:"roomBounds,omitempty"`
	FloorY             *float32               `json:"floorY,omitempty"`
	CeilingY           *float32               `json:"ceilingY,omitempty"`
	SemanticCounts     map[string]int         `json:"semanticCounts,omitempty"`
	NearbySemantics    *botNearbyWorldContext `json:"nearbySemantics,omitempty"`
}

type botCachedXRMeshChunk struct {
	ID         string
	Transform  protocol.Transform
	VerticesMm []int16
	Indices    []uint16
	Semantics  []uint8
}

// botWorldSemanticIndex maintains a pure-Go spatial cache and semantic cluster index
// of the active room's XR scanned mesh chunks.
type botWorldSemanticIndex struct {
	mu                 sync.RWMutex
	roomID             uint32
	worldType          protocol.RoomWorldType
	worldOwnerPlayerID uint32
	worldOwnerName     string
	revision           uint64
	updatedAt          int64
	chunks             map[string]botCachedXRMeshChunk

	dirty          bool
	objects        []botSemanticObject
	semanticCounts map[string]int
	roomBounds     *botAABB
	floorY         *float32
	ceilingY       *float32
}

func newBotWorldSemanticIndex() *botWorldSemanticIndex {
	return &botWorldSemanticIndex{
		chunks:         make(map[string]botCachedXRMeshChunk),
		semanticCounts: make(map[string]int),
	}
}

func (idx *botWorldSemanticIndex) SetRoomWorld(roomID uint32, worldType protocol.RoomWorldType, ownerPlayerID uint32, ownerName string) {
	wt := protocol.NormalizeRoomWorldType(worldType)
	idx.mu.Lock()
	defer idx.mu.Unlock()

	roomChanged := roomID != 0 && idx.roomID != 0 && roomID != idx.roomID
	idx.roomID = roomID
	idx.worldType = wt
	idx.worldOwnerPlayerID = ownerPlayerID
	idx.worldOwnerName = ownerName

	if roomChanged || wt != protocol.WorldTypeXR {
		idx.clearChunksLocked()
	}
}

func (idx *botWorldSemanticIndex) ApplySync(ev protocol.XRWorldSyncData) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	if ev.RoomID != 0 && idx.roomID != 0 && ev.RoomID != idx.roomID {
		idx.clearChunksLocked()
	}
	if ev.RoomID != 0 {
		idx.roomID = ev.RoomID
	}
	idx.worldType = protocol.WorldTypeXR
	idx.revision = ev.Revision
	idx.updatedAt = time.Now().UnixMilli()

	if ev.Reset {
		idx.chunks = make(map[string]botCachedXRMeshChunk)
	}
	for _, id := range ev.MeshRemoved {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			delete(idx.chunks, trimmed)
		}
	}
	for _, chunk := range ev.MeshUpserts {
		id := strings.TrimSpace(chunk.ID)
		if id == "" {
			continue
		}
		verts, indices, semantics, err := protocol.DecodeXRMeshPayload(chunk.PayloadB64)
		if err != nil {
			continue
		}
		idx.chunks[id] = botCachedXRMeshChunk{
			ID:         id,
			Transform:  chunk.Transform,
			VerticesMm: verts,
			Indices:    indices,
			Semantics:  semantics,
		}
	}
	idx.dirty = true
}

func (idx *botWorldSemanticIndex) Clear() {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	idx.roomID = 0
	idx.worldType = protocol.WorldTypeDefault
	idx.worldOwnerPlayerID = 0
	idx.worldOwnerName = ""
	idx.revision = 0
	idx.updatedAt = 0
	idx.clearChunksLocked()
}

func (idx *botWorldSemanticIndex) clearChunksLocked() {
	idx.chunks = make(map[string]botCachedXRMeshChunk)
	idx.dirty = false
	idx.objects = nil
	idx.semanticCounts = make(map[string]int)
	idx.roomBounds = nil
	idx.floorY = nil
	idx.ceilingY = nil
}

func (idx *botWorldSemanticIndex) ensureRebuiltLocked() {
	if !idx.dirty {
		return
	}
	idx.rebuildLocked()
	idx.dirty = false
}

type xrTriSample struct {
	area   float64
	cx, cy float64
	cz     float64
	nx, ny float64
	nz     float64
	minX   float64
	maxX   float64
	minY   float64
	maxY   float64
	minZ   float64
	maxZ   float64
}

type xrClusterRule struct {
	maxGap       float64
	cellSize     float64
	minNormalDot float64
	minAreaM2    float64
}

type xrCellKey struct {
	ix, iy, iz int
}

type xrCellClusterEntry struct {
	root                     int
	minX, maxX               float64
	minY, maxY               float64
	minZ, maxZ               float64
	nx, ny, nz               float64
}

type xrComponentAgg struct {
	area                   float64
	triCount               int
	cSumX, cSumY, cSumZ    float64
	nSumX, nSumY, nSumZ    float64
	minX, maxX             float64
	minY, maxY             float64
	minZ, maxZ             float64
}

func getXRSemanticClusterRule(semID uint8) xrClusterRule {
	switch semID {
	case 17: // SCREEN
		return xrClusterRule{maxGap: 0.08, cellSize: 0.16, minNormalDot: -1, minAreaM2: 0.08}
	case 23: // WALL_ART
		return xrClusterRule{maxGap: 0.08, cellSize: 0.16, minNormalDot: -1, minAreaM2: 0.10}
	case 9: // CHAIR
		return xrClusterRule{maxGap: 0.10, cellSize: 0.20, minNormalDot: -1, minAreaM2: 0.15}
	case 1, 2: // FLOOR, CEILING
		return xrClusterRule{maxGap: 0.25, cellSize: 0.50, minNormalDot: 0.50, minAreaM2: defaultXRSemanticMinAreaM2}
	case 3, 18: // WALL, VIRTUAL_WALL
		return xrClusterRule{maxGap: 0.25, cellSize: 0.50, minNormalDot: 0.55, minAreaM2: defaultXRSemanticMinAreaM2}
	default:
		return xrClusterRule{maxGap: 0.12, cellSize: 0.24, minNormalDot: -1, minAreaM2: defaultXRSemanticMinAreaM2}
	}
}

func resolveTriangleSemanticID(s0, s1, s2 uint8) uint8 {
	if s0 == s1 || s0 == s2 {
		return s0
	}
	if s1 == s2 {
		return s1
	}
	if s0 != 0 {
		return s0
	}
	if s1 != 0 {
		return s1
	}
	return s2
}

func aabbGapSq(
	aMinX, aMaxX, aMinY, aMaxY, aMinZ, aMaxZ float64,
	bMinX, bMaxX, bMinY, bMaxY, bMinZ, bMaxZ float64,
) float64 {
	gx := math.Max(0, math.Max(aMinX-bMaxX, bMinX-aMaxX))
	gy := math.Max(0, math.Max(aMinY-bMaxY, bMinY-aMaxY))
	gz := math.Max(0, math.Max(aMinZ-bMaxZ, bMinZ-aMaxZ))
	return gx*gx + gy*gy + gz*gz
}

func normalizeQuat(q [4]float32) (qx, qy, qz, qw float64) {
	qx, qy, qz, qw = float64(q[0]), float64(q[1]), float64(q[2]), float64(q[3])
	nSq := qx*qx + qy*qy + qz*qz + qw*qw
	if nSq < 1e-12 {
		return 0, 0, 0, 1
	}
	inv := 1.0 / math.Sqrt(nSq)
	return qx * inv, qy * inv, qz * inv, qw * inv
}

func transformPointQuat(px, py, pz, tx, ty, tz, qx, qy, qz, qw float64) (x, y, z float64) {
	// v' = v + 2*qw*(q_xyz x v) + 2*(q_xyz x (q_xyz x v)) + t
	uvx := qy*pz - qz*py
	uvy := qz*px - qx*pz
	uvz := qx*py - qy*px

	uuvx := qy*uvz - qz*uvy
	uuvy := qz*uvx - qx*uvz
	uuvz := qx*uvy - qy*uvx

	return px + 2*(qw*uvx+uuvx) + tx,
		py + 2*(qw*uvy+uuvy) + ty,
		pz + 2*(qw*uvz+uuvz) + tz
}

func (idx *botWorldSemanticIndex) rebuildLocked() {
	idx.objects = nil
	idx.semanticCounts = make(map[string]int)
	idx.roomBounds = nil
	idx.floorY = nil
	idx.ceilingY = nil

	if len(idx.chunks) == 0 {
		return
	}

	bySem := make(map[uint8][]xrTriSample)
	hasAnyVert := false
	roomMinX, roomMinY, roomMinZ := math.Inf(1), math.Inf(1), math.Inf(1)
	roomMaxX, roomMaxY, roomMaxZ := math.Inf(-1), math.Inf(-1), math.Inf(-1)

	floorAreaSum := 0.0
	floorYSum := 0.0
	ceilAreaSum := 0.0
	ceilYSum := 0.0

	for _, chunk := range idx.chunks {
		tx := float64(chunk.Transform.Pos[0])
		ty := float64(chunk.Transform.Pos[1])
		tz := float64(chunk.Transform.Pos[2])
		qx, qy, qz, qw := normalizeQuat(chunk.Transform.Rot)

		vertexCount := len(chunk.VerticesMm) / 3
		worldPos := make([]float64, vertexCount*3)
		for v := 0; v < vertexCount; v++ {
			lx := float64(chunk.VerticesMm[v*3]) * 0.001
			ly := float64(chunk.VerticesMm[v*3+1]) * 0.001
			lz := float64(chunk.VerticesMm[v*3+2]) * 0.001
			wx, wy, wz := transformPointQuat(lx, ly, lz, tx, ty, tz, qx, qy, qz, qw)
			worldPos[v*3] = wx
			worldPos[v*3+1] = wy
			worldPos[v*3+2] = wz

			if !hasAnyVert {
				hasAnyVert = true
				roomMinX, roomMaxX = wx, wx
				roomMinY, roomMaxY = wy, wy
				roomMinZ, roomMaxZ = wz, wz
			} else {
				if wx < roomMinX {
					roomMinX = wx
				} else if wx > roomMaxX {
					roomMaxX = wx
				}
				if wy < roomMinY {
					roomMinY = wy
				} else if wy > roomMaxY {
					roomMaxY = wy
				}
				if wz < roomMinZ {
					roomMinZ = wz
				} else if wz > roomMaxZ {
					roomMaxZ = wz
				}
			}
		}

		if len(chunk.Semantics) != vertexCount {
			continue
		}

		for i := 0; i+2 < len(chunk.Indices); i += 3 {
			ia := int(chunk.Indices[i])
			ib := int(chunk.Indices[i+1])
			ic := int(chunk.Indices[i+2])
			semID := resolveTriangleSemanticID(chunk.Semantics[ia], chunk.Semantics[ib], chunk.Semantics[ic])
			if semID == 0 {
				continue
			}

			ax, ay, az := worldPos[ia*3], worldPos[ia*3+1], worldPos[ia*3+2]
			bx, by, bz := worldPos[ib*3], worldPos[ib*3+1], worldPos[ib*3+2]
			cx, cy, cz := worldPos[ic*3], worldPos[ic*3+1], worldPos[ic*3+2]

			e1x, e1y, e1z := bx-ax, by-ay, bz-az
			e2x, e2y, e2z := cx-ax, cy-ay, cz-az
			crossX := e1y*e2z - e1z*e2y
			crossY := e1z*e2x - e1x*e2z
			crossZ := e1x*e2y - e1y*e2x
			crossLen := math.Sqrt(crossX*crossX + crossY*crossY + crossZ*crossZ)
			area := crossLen * 0.5
			if area < 1e-6 {
				continue
			}

			centroidY := (ay + by + cy) / 3.0
			if semID == 1 { // FLOOR
				floorAreaSum += area
				floorYSum += centroidY * area
			} else if semID == 2 { // CEILING
				ceilAreaSum += area
				ceilYSum += centroidY * area
			}

			bySem[semID] = append(bySem[semID], xrTriSample{
				area: area,
				cx:   (ax + bx + cx) / 3.0,
				cy:   centroidY,
				cz:   (az + bz + cz) / 3.0,
				nx:   crossX / crossLen,
				ny:   crossY / crossLen,
				nz:   crossZ / crossLen,
				minX: math.Min(ax, math.Min(bx, cx)),
				maxX: math.Max(ax, math.Max(bx, cx)),
				minY: math.Min(ay, math.Min(by, cy)),
				maxY: math.Max(ay, math.Max(by, cy)),
				minZ: math.Min(az, math.Min(bz, cz)),
				maxZ: math.Max(az, math.Max(bz, cz)),
			})
		}
	}

	if hasAnyVert {
		idx.roomBounds = &botAABB{
			Min: [3]float32{roundF32(roomMinX), roundF32(roomMinY), roundF32(roomMinZ)},
			Max: [3]float32{roundF32(roomMaxX), roundF32(roomMaxY), roundF32(roomMaxZ)},
		}
	}
	if floorAreaSum > 0 {
		v := roundF32(floorYSum / floorAreaSum)
		idx.floorY = &v
	} else if hasAnyVert {
		v := roundF32(roomMinY)
		idx.floorY = &v
	}
	if ceilAreaSum > 0 {
		v := roundF32(ceilYSum / ceilAreaSum)
		idx.ceilingY = &v
	}

	var rawObjects []botSemanticObject
	for semID, tris := range bySem {
		count := len(tris)
		if count == 0 {
			continue
		}
		rule := getXRSemanticClusterRule(semID)
		maxGapSq := rule.maxGap * rule.maxGap
		halfGap := rule.maxGap * 0.5

		parent := make([]int, count)
		for i := range parent {
			parent[i] = i
		}
		find := func(x int) int {
			cur := x
			for parent[cur] != cur {
				parent[cur] = parent[parent[cur]]
				cur = parent[cur]
			}
			return cur
		}

		cells := make(map[xrCellKey][]xrCellClusterEntry)
		for i := 0; i < count; i++ {
			tri := tris[i]
			ix0 := int(math.Floor((tri.minX - halfGap) / rule.cellSize))
			ix1 := int(math.Floor((tri.maxX + halfGap) / rule.cellSize))
			iy0 := int(math.Floor((tri.minY - halfGap) / rule.cellSize))
			iy1 := int(math.Floor((tri.maxY + halfGap) / rule.cellSize))
			iz0 := int(math.Floor((tri.minZ - halfGap) / rule.cellSize))
			iz1 := int(math.Floor((tri.maxZ + halfGap) / rule.cellSize))

			if ix1-ix0 >= maxCellSpanPerAxis {
				mid := int(math.Floor(tri.cx / rule.cellSize))
				ix0, ix1 = mid-12, mid+11
			}
			if iy1-iy0 >= maxCellSpanPerAxis {
				mid := int(math.Floor(tri.cy / rule.cellSize))
				iy0, iy1 = mid-12, mid+11
			}
			if iz1-iz0 >= maxCellSpanPerAxis {
				mid := int(math.Floor(tri.cz / rule.cellSize))
				iz0, iz1 = mid-12, mid+11
			}

			for ix := ix0; ix <= ix1; ix++ {
				for iy := iy0; iy <= iy1; iy++ {
					for iz := iz0; iz <= iz1; iz++ {
						key := xrCellKey{ix: ix, iy: iy, iz: iz}
						bucket := cells[key]
						if len(bucket) == 0 {
							cells[key] = []xrCellClusterEntry{{
								root: find(i),
								minX: tri.minX, maxX: tri.maxX,
								minY: tri.minY, maxY: tri.maxY,
								minZ: tri.minZ, maxZ: tri.maxZ,
								nx: tri.nx, ny: tri.ny, nz: tri.nz,
							}}
							continue
						}

						curRoot := find(i)
						mergedIdx := -1
						for b := len(bucket) - 1; b >= 0; b-- {
							entry := &bucket[b]
							entryRoot := find(entry.root)
							entry.root = entryRoot

							if aabbGapSq(
								tri.minX, tri.maxX, tri.minY, tri.maxY, tri.minZ, tri.maxZ,
								entry.minX, entry.maxX, entry.minY, entry.maxY, entry.minZ, entry.maxZ,
							) > maxGapSq {
								continue
							}
							if rule.minNormalDot > -1 {
								dot := tri.nx*entry.nx + tri.ny*entry.ny + tri.nz*entry.nz
								if dot < rule.minNormalDot {
									continue
								}
							}

							if entryRoot != curRoot {
								keep, drop := curRoot, entryRoot
								if entryRoot < curRoot {
									keep, drop = entryRoot, curRoot
								}
								parent[drop] = keep
								curRoot = keep
							}

							if mergedIdx < 0 {
								entry.root = curRoot
								if tri.minX < entry.minX {
									entry.minX = tri.minX
								}
								if tri.maxX > entry.maxX {
									entry.maxX = tri.maxX
								}
								if tri.minY < entry.minY {
									entry.minY = tri.minY
								}
								if tri.maxY > entry.maxY {
									entry.maxY = tri.maxY
								}
								if tri.minZ < entry.minZ {
									entry.minZ = tri.minZ
								}
								if tri.maxZ > entry.maxZ {
									entry.maxZ = tri.maxZ
								}
								mergedIdx = b
							} else {
								merged := &bucket[mergedIdx]
								merged.root = curRoot
								if entry.minX < merged.minX {
									merged.minX = entry.minX
								}
								if entry.maxX > merged.maxX {
									merged.maxX = entry.maxX
								}
								if entry.minY < merged.minY {
									merged.minY = entry.minY
								}
								if entry.maxY > merged.maxY {
									merged.maxY = entry.maxY
								}
								if entry.minZ < merged.minZ {
									merged.minZ = entry.minZ
								}
								if entry.maxZ > merged.maxZ {
									merged.maxZ = entry.maxZ
								}
								bucket = append(bucket[:b], bucket[b+1:]...)
								if mergedIdx > b {
									mergedIdx--
								}
							}
						}
						if mergedIdx < 0 {
							bucket = append(bucket, xrCellClusterEntry{
								root: curRoot,
								minX: tri.minX, maxX: tri.maxX,
								minY: tri.minY, maxY: tri.maxY,
								minZ: tri.minZ, maxZ: tri.maxZ,
								nx: tri.nx, ny: tri.ny, nz: tri.nz,
							})
						}
						cells[key] = bucket
					}
				}
			}
		}

		comps := make(map[int]*xrComponentAgg)
		for i := 0; i < count; i++ {
			root := find(i)
			tri := tris[i]
			agg, ok := comps[root]
			if !ok {
				agg = &xrComponentAgg{
					minX: tri.minX, maxX: tri.maxX,
					minY: tri.minY, maxY: tri.maxY,
					minZ: tri.minZ, maxZ: tri.maxZ,
				}
				comps[root] = agg
			} else {
				if tri.minX < agg.minX {
					agg.minX = tri.minX
				}
				if tri.maxX > agg.maxX {
					agg.maxX = tri.maxX
				}
				if tri.minY < agg.minY {
					agg.minY = tri.minY
				}
				if tri.maxY > agg.maxY {
					agg.maxY = tri.maxY
				}
				if tri.minZ < agg.minZ {
					agg.minZ = tri.minZ
				}
				if tri.maxZ > agg.maxZ {
					agg.maxZ = tri.maxZ
				}
			}
			agg.area += tri.area
			agg.triCount++
			agg.cSumX += tri.cx * tri.area
			agg.cSumY += tri.cy * tri.area
			agg.cSumZ += tri.cz * tri.area
			agg.nSumX += tri.nx * tri.area
			agg.nSumY += tri.ny * tri.area
			agg.nSumZ += tri.nz * tri.area
		}

		semCode := protocol.XRSemanticCode(semID)
		semZh := xrSemanticZh(semCode)
		surfType := xrSemanticSurfaceType(semID)
		for _, agg := range comps {
			if agg.area < rule.minAreaM2 {
				continue
			}
			cx := agg.cSumX / agg.area
			cy := agg.cSumY / agg.area
			cz := agg.cSumZ / agg.area

			nx, ny, nz := agg.nSumX, agg.nSumY, agg.nSumZ
			nLen := math.Sqrt(nx*nx + ny*ny + nz*nz)
			if nLen > 1e-6 {
				nx, ny, nz = nx/nLen, ny/nLen, nz/nLen
			} else {
				nx, ny, nz = 0, 1, 0
			}

			rawObjects = append(rawObjects, botSemanticObject{
				SemanticID: semID,
				Semantic:   semCode,
				SemanticZh: semZh,
				SurfaceType: surfType,
				Center: [3]float32{
					roundF32(cx),
					roundF32(cy),
					roundF32(cz),
				},
				BoundsMin: [3]float32{
					roundF32(agg.minX),
					roundF32(agg.minY),
					roundF32(agg.minZ),
				},
				BoundsMax: [3]float32{
					roundF32(agg.maxX),
					roundF32(agg.maxY),
					roundF32(agg.maxZ),
				},
				Size: [3]float32{
					roundF32(agg.maxX - agg.minX),
					roundF32(agg.maxY - agg.minY),
					roundF32(agg.maxZ - agg.minZ),
				},
				Normal: [3]float32{
					roundF32(nx),
					roundF32(ny),
					roundF32(nz),
				},
				AreaM2:        roundFloat(agg.area, 1000),
				TriangleCount: agg.triCount,
			})
		}
	}

	sort.Slice(rawObjects, func(i, j int) bool {
		a, b := rawObjects[i], rawObjects[j]
		if a.Semantic != b.Semantic {
			return a.Semantic < b.Semantic
		}
		if a.AreaM2 != b.AreaM2 {
			return a.AreaM2 > b.AreaM2
		}
		if a.Center[0] != b.Center[0] {
			return a.Center[0] < b.Center[0]
		}
		if a.Center[2] != b.Center[2] {
			return a.Center[2] < b.Center[2]
		}
		return a.Center[1] < b.Center[1]
	})

	counts := make(map[string]int)
	for i := range rawObjects {
		sem := rawObjects[i].Semantic
		counts[sem]++
		rawObjects[i].ID = fmt.Sprintf("%s_%d", strings.ToLower(sem), counts[sem])
	}

	idx.objects = rawObjects
	idx.semanticCounts = counts
}

func (idx *botWorldSemanticIndex) Query(q botWorldSemanticsQuery) botWorldSemanticsResult {
	idx.mu.Lock()
	idx.ensureRebuiltLocked()

	countsCopy := make(map[string]int, len(idx.semanticCounts))
	for k, v := range idx.semanticCounts {
		countsCopy[k] = v
	}

	var boundsCopy *botAABB
	if idx.roomBounds != nil {
		b := *idx.roomBounds
		boundsCopy = &b
	}
	var floorCopy *float32
	if idx.floorY != nil {
		v := *idx.floorY
		floorCopy = &v
	}
	var ceilCopy *float32
	if idx.ceilingY != nil {
		v := *idx.ceilingY
		ceilCopy = &v
	}

	res := botWorldSemanticsResult{
		RoomID:             idx.roomID,
		WorldType:          idx.worldType,
		WorldTypeName:      idx.worldType.String(),
		WorldOwnerPlayerID: idx.worldOwnerPlayerID,
		WorldOwnerName:     idx.worldOwnerName,
		Revision:           idx.revision,
		UpdatedAt:          idx.updatedAt,
		ChunkCount:         len(idx.chunks),
		TotalObjectCount:   len(idx.objects),
		RoomBounds:         boundsCopy,
		FloorY:             floorCopy,
		CeilingY:           ceilCopy,
		SemanticCounts:     countsCopy,
		Objects:            []botSemanticObject{},
	}

	origin := strings.ToLower(strings.TrimSpace(q.Origin))
	if origin == "" {
		origin = "self"
	}
	if origin != "room" {
		ref := &botWorldReference{
			Origin:     origin,
			Pos:        [3]float32{roundF32(float64(q.RefPos[0])), roundF32(float64(q.RefPos[1])), roundF32(float64(q.RefPos[2]))},
			PlayerID:   q.RefPlayerID,
			PlayerName: q.RefPlayerName,
		}
		if q.HasYaw {
			y := roundFloat(q.RefYaw, 10000)
			ref.Yaw = &y
		}
		res.Reference = ref
	}

	semFilter := buildSemanticFilterSet(q.Semantics)
	filtered := make([]botSemanticObject, 0, len(idx.objects))
	for _, baseObj := range idx.objects {
		if len(semFilter) > 0 && !semFilter[baseObj.Semantic] {
			continue
		}
		if !q.IncludeStructural && isStructuralSemantic(baseObj.SemanticID) {
			continue
		}

		obj := baseObj
		if origin != "room" {
			dist, cDist, bearing, dir := computeObjectRelation(obj, q.RefPos, q.RefYaw, q.HasYaw)
			obj.Distance = dist
			obj.CenterDistance = cDist
			if q.HasYaw {
				bVal := bearing
				obj.BearingDeg = &bVal
				obj.Direction = dir
			}
			if q.Radius > 0 && dist > q.Radius {
				continue
			}
		}
		filtered = append(filtered, obj)
	}
	idx.mu.Unlock()

	if origin == "room" {
		sort.Slice(filtered, func(i, j int) bool {
			if filtered[i].AreaM2 != filtered[j].AreaM2 {
				return filtered[i].AreaM2 > filtered[j].AreaM2
			}
			return filtered[i].ID < filtered[j].ID
		})
	} else {
		sort.Slice(filtered, func(i, j int) bool {
			if filtered[i].Distance != filtered[j].Distance {
				return filtered[i].Distance < filtered[j].Distance
			}
			if filtered[i].CenterDistance != filtered[j].CenterDistance {
				return filtered[i].CenterDistance < filtered[j].CenterDistance
			}
			return filtered[i].AreaM2 > filtered[j].AreaM2
		})
	}

	maxObj := q.MaxObjects
	if maxObj <= 0 {
		maxObj = defaultWorldQueryMaxObj
	} else if maxObj > maxWorldQueryObj {
		maxObj = maxWorldQueryObj
	}
	if len(filtered) > maxObj {
		filtered = filtered[:maxObj]
	}

	res.ReturnedCount = len(filtered)
	res.Objects = filtered
	return res
}

func (idx *botWorldSemanticIndex) BuildNearbyContext(
	selfPos [3]float32,
	selfYaw float64,
	speakerPos *[3]float32,
	speakerName string,
	radiusM float64,
) *botNearbyWorldContext {
	if radiusM <= 0 {
		radiusM = defaultBotNearbyRadiusM
	}

	idx.mu.Lock()
	if idx.worldType != protocol.WorldTypeXR || len(idx.chunks) == 0 {
		idx.mu.Unlock()
		return nil
	}
	idx.ensureRebuiltLocked()

	roomID := idx.roomID
	rev := idx.revision
	chunkCount := len(idx.chunks)
	totalObjCount := len(idx.objects)
	var floorCopy *float32
	if idx.floorY != nil {
		v := *idx.floorY
		floorCopy = &v
	}
	var ceilCopy *float32
	if idx.ceilingY != nil {
		v := *idx.ceilingY
		ceilCopy = &v
	}
	objsSnapshot := make([]botSemanticObject, len(idx.objects))
	copy(objsSnapshot, idx.objects)
	idx.mu.Unlock()

	aroundSelf := selectNearbyItems(objsSnapshot, selfPos, selfYaw, true, radiusM, 6)
	var aroundSpeaker []botNearbySemanticItem
	var speakerPosCopy *[3]float32
	if speakerPos != nil {
		sp := [3]float32{roundF32(float64(speakerPos[0])), roundF32(float64(speakerPos[1])), roundF32(float64(speakerPos[2]))}
		speakerPosCopy = &sp
		aroundSpeaker = selectNearbyItems(objsSnapshot, *speakerPos, 0, false, defaultSpeakerNearbyRadius, 5)
	}

	summary := formatNearbyWorldSummary(chunkCount, totalObjCount, aroundSelf, speakerName, aroundSpeaker)
	return &botNearbyWorldContext{
		WorldType:        protocol.WorldTypeXR,
		WorldTypeName:    protocol.WorldTypeXR.String(),
		RoomID:           roomID,
		Revision:         rev,
		ChunkCount:       chunkCount,
		TotalObjectCount: totalObjCount,
		RadiusM:          roundFloat(radiusM, 100),
		FloorY:           floorCopy,
		CeilingY:         ceilCopy,
		AroundSelf:       aroundSelf,
		SpeakerName:      speakerName,
		SpeakerPos:       speakerPosCopy,
		AroundSpeaker:    aroundSpeaker,
		SummaryText:      summary,
	}
}

func (idx *botWorldSemanticIndex) Summary(selfPos [3]float32, selfYaw float64) botWorldSummary {
	idx.mu.Lock()
	if idx.worldType == protocol.WorldTypeXR && len(idx.chunks) > 0 {
		idx.ensureRebuiltLocked()
	}
	summary := botWorldSummary{
		WorldType:          idx.worldType,
		WorldTypeName:      idx.worldType.String(),
		WorldOwnerPlayerID: idx.worldOwnerPlayerID,
		WorldOwnerName:     idx.worldOwnerName,
		Revision:           idx.revision,
		UpdatedAt:          idx.updatedAt,
		ChunkCount:         len(idx.chunks),
		ObjectCount:        len(idx.objects),
	}
	if idx.roomBounds != nil {
		b := *idx.roomBounds
		summary.RoomBounds = &b
	}
	if idx.floorY != nil {
		v := *idx.floorY
		summary.FloorY = &v
	}
	if idx.ceilingY != nil {
		v := *idx.ceilingY
		summary.CeilingY = &v
	}
	if len(idx.semanticCounts) > 0 {
		counts := make(map[string]int, len(idx.semanticCounts))
		for k, v := range idx.semanticCounts {
			counts[k] = v
		}
		summary.SemanticCounts = counts
	}
	idx.mu.Unlock()

	if summary.WorldType == protocol.WorldTypeXR && summary.ChunkCount > 0 {
		summary.NearbySemantics = idx.BuildNearbyContext(selfPos, selfYaw, nil, "", defaultBotNearbyRadiusM)
	}
	return summary
}

func selectNearbyItems(
	objects []botSemanticObject,
	refPos [3]float32,
	refYaw float64,
	hasYaw bool,
	radiusM float64,
	maxItems int,
) []botNearbySemanticItem {
	type scored struct {
		obj  botSemanticObject
		item botNearbySemanticItem
	}
	var nonStructural []scored
	var structural []scored

	for _, obj := range objects {
		dist, _, bearing, dir := computeObjectRelation(obj, refPos, refYaw, hasYaw)
		if dist > radiusM {
			continue
		}
		it := botNearbySemanticItem{
			ID:         obj.ID,
			Semantic:   obj.Semantic,
			SemanticZh: obj.SemanticZh,
			Distance:   dist,
			Center:     obj.Center,
			Size:       obj.Size,
			AreaM2:     obj.AreaM2,
		}
		if hasYaw {
			bVal := bearing
			it.BearingDeg = &bVal
			it.Direction = dir
		}
		entry := scored{obj: obj, item: it}
		if isStructuralSemantic(obj.SemanticID) {
			structural = append(structural, entry)
		} else {
			nonStructural = append(nonStructural, entry)
		}
	}

	sortFn := func(list []scored) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].item.Distance != list[j].item.Distance {
				return list[i].item.Distance < list[j].item.Distance
			}
			return list[i].item.AreaM2 > list[j].item.AreaM2
		})
	}
	sortFn(nonStructural)
	sortFn(structural)

	out := make([]botNearbySemanticItem, 0, maxItems)
	for _, s := range nonStructural {
		out = append(out, s.item)
		if len(out) >= maxItems {
			return out
		}
	}
	// If fewer than 4 non-structural objects are nearby, include closest structural surfaces (skip CEILING unless nothing else)
	if len(out) < 4 {
		for _, s := range structural {
			if s.obj.SemanticID == 2 && len(out) > 0 {
				continue
			}
			out = append(out, s.item)
			if len(out) >= maxItems || len(out) >= 4 {
				break
			}
		}
	}
	return out
}

func formatNearbyWorldSummary(
	chunkCount int,
	totalObjectCount int,
	aroundSelf []botNearbySemanticItem,
	speakerName string,
	aroundSpeaker []botNearbySemanticItem,
) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("XR空间(%d块网格, %d个语义物体)", chunkCount, totalObjectCount))

	if len(aroundSelf) > 0 {
		items := make([]string, 0, len(aroundSelf))
		for _, it := range aroundSelf {
			dirPart := it.Direction
			if dirPart != "" {
				items = append(items, fmt.Sprintf("%s(%s%.1fm, %.1f×%.1f×%.1fm)",
					it.SemanticZh, dirPart, it.Distance, it.Size[0], it.Size[1], it.Size[2]))
			} else {
				items = append(items, fmt.Sprintf("%s(%.1fm)", it.SemanticZh, it.Distance))
			}
		}
		parts = append(parts, "Bot附近: "+strings.Join(items, "、"))
	} else {
		parts = append(parts, "Bot附近暂无近距离已知语义物体")
	}

	if len(aroundSpeaker) > 0 {
		who := strings.TrimSpace(speakerName)
		if who == "" {
			who = "说话人"
		}
		items := make([]string, 0, len(aroundSpeaker))
		for _, it := range aroundSpeaker {
			items = append(items, fmt.Sprintf("%s(%.1fm)", it.SemanticZh, it.Distance))
		}
		parts = append(parts, fmt.Sprintf("%s附近: %s", who, strings.Join(items, "、")))
	}

	return strings.Join(parts, " | ")
}

func computeObjectRelation(obj botSemanticObject, refPos [3]float32, refYaw float64, hasYaw bool) (dist float64, centerDist float64, bearingDeg float64, direction string) {
	rx, ry, rz := float64(refPos[0]), float64(refPos[1]), float64(refPos[2])
	nx := clampFloat(rx, float64(obj.BoundsMin[0]), float64(obj.BoundsMax[0]))
	ny := clampFloat(ry, float64(obj.BoundsMin[1]), float64(obj.BoundsMax[1]))
	nz := clampFloat(rz, float64(obj.BoundsMin[2]), float64(obj.BoundsMax[2]))

	dx, dy, dz := nx-rx, ny-ry, nz-rz
	dist = roundFloat(math.Sqrt(dx*dx+dy*dy+dz*dz), 1000)

	cdx := float64(obj.Center[0]) - rx
	cdy := float64(obj.Center[1]) - ry
	cdz := float64(obj.Center[2]) - rz
	centerDist = roundFloat(math.Sqrt(cdx*cdx+cdy*cdy+cdz*cdz), 1000)

	if hasYaw {
		bx, bz := dx, dz
		if bx*bx+bz*bz < 1e-4 {
			bx, bz = cdx, cdz
		}
		fwdX := math.Sin(refYaw)
		fwdZ := math.Cos(refYaw)
		rightX := -math.Cos(refYaw)
		rightZ := math.Sin(refYaw)
		fwdComp := bx*fwdX + bz*fwdZ
		rightComp := bx*rightX + bz*rightZ
		b := math.Atan2(rightComp, fwdComp) * 180.0 / math.Pi
		bearingDeg = roundFloat(b, 10)
		direction = directionZhFromBearing(bearingDeg)
	}
	return dist, centerDist, bearingDeg, direction
}

func directionZhFromBearing(deg float64) string {
	switch {
	case deg >= -22.5 && deg <= 22.5:
		return "正前方"
	case deg > 22.5 && deg <= 67.5:
		return "右前方"
	case deg > 67.5 && deg <= 112.5:
		return "右侧"
	case deg > 112.5 && deg <= 157.5:
		return "右后方"
	case deg > 157.5 || deg <= -157.5:
		return "后方"
	case deg > -157.5 && deg <= -112.5:
		return "左后方"
	case deg > -112.5 && deg <= -67.5:
		return "左侧"
	default:
		return "左前方"
	}
}

func yawFromQuat(q [4]float32) float64 {
	return math.Atan2(2*float64(q[3]*q[1]+q[0]*q[2]), 1-2*float64(q[1]*q[1]+q[2]*q[2]))
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func roundFloat(v, scale float64) float64 {
	return math.Round(v*scale) / scale
}

func roundF32(v float64) float32 {
	return float32(math.Round(v*1000) / 1000)
}

func isStructuralSemantic(semID uint8) bool {
	switch semID {
	case 1, 2, 3, 18: // FLOOR, CEILING, WALL, VIRTUAL_WALL
		return true
	default:
		return false
	}
}

func xrSemanticSurfaceType(semID uint8) string {
	switch semID {
	case 1:
		return "floor"
	case 2:
		return "ceiling"
	case 3, 18:
		return "wall"
	case 4, 5, 6, 24:
		return "opening"
	case 7, 8, 9, 14, 15:
		return "furniture"
	case 17, 19, 20, 21, 22:
		return "appliance"
	default:
		return "other"
	}
}

var xrSemanticZhMap = map[string]string{
	"UNKNOWN":         "未知物体",
	"FLOOR":           "地板",
	"CEILING":         "天花板",
	"WALL":            "墙面",
	"DOOR":            "门",
	"WINDOW":          "窗户",
	"OPENING":         "洞口",
	"TABLE":           "桌子",
	"SOFA":            "沙发",
	"CHAIR":           "椅子",
	"HUMAN":           "人物",
	"BEAM":            "横梁",
	"COLUMN":          "柱子",
	"CURTAIN":         "窗帘",
	"CABINET":         "柜子",
	"BED":             "床",
	"PLANT":           "植物",
	"SCREEN":          "屏幕",
	"VIRTUAL_WALL":    "虚拟墙",
	"REFRIGERATOR":    "冰箱",
	"WASHING_MACHINE": "洗衣机",
	"AIR_CONDITIONER": "空调",
	"LAMP":            "灯具",
	"WALL_ART":        "墙画",
	"STAIRWAY":        "楼梯",
}

func xrSemanticZh(code string) string {
	if zh, ok := xrSemanticZhMap[strings.ToUpper(strings.TrimSpace(code))]; ok {
		return zh
	}
	return "未知物体"
}

func buildSemanticFilterSet(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]bool, len(names))
	for _, raw := range names {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		upper := strings.ToUpper(trimmed)
		if _, ok := xrSemanticZhMap[upper]; ok {
			out[upper] = true
			continue
		}
		for code, zh := range xrSemanticZhMap {
			if trimmed == zh {
				out[code] = true
				break
			}
		}
	}
	return out
}
