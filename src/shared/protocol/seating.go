package protocol

import "math"

// RoomLayoutType controls how player seats are arranged inside a room.
type RoomLayoutType uint8

const (
	// RoomLayoutRound (0) places seats around a 2.50m diameter circle with 12 o'clock reserved for Screen.
	RoomLayoutRound RoomLayoutType = 0
	// RoomLayoutSideBySide (1) places seats in parallel rows facing -Z (Screen direction).
	RoomLayoutSideBySide RoomLayoutType = 1
)

const (
	RoundBaseRadius   = 1.875 // Diameter 3.75m (1.5x of 2.50m); 8-point chord = 2*1.875*sin(22.5°) ≈ 1.4351m (~1.44m)
	RoundRingStep     = 1.50
	SideBySideSpacing = 0.96
	SideBySideBaseZ   = 1.25
	SideBySideRowStep = 1.20
	SeatsPerGroup     = 7
)

// NormalizeRoomLayout clamps unknown values to the default RoomLayoutRound (0).
func NormalizeRoomLayout(v RoomLayoutType) RoomLayoutType {
	if v == RoomLayoutSideBySide {
		return RoomLayoutSideBySide
	}
	return RoomLayoutRound
}

func (l RoomLayoutType) String() string {
	if NormalizeRoomLayout(l) == RoomLayoutSideBySide {
		return "Side by side"
	}
	return "Round"
}

// ComputeSeatTransform computes the authoritative spawn/reset Transform for seatIndex (>= 1)
// in the given room layout. VRM models face +Z in local space.
func ComputeSeatTransform(layout RoomLayoutType, seatIndex int) Transform {
	if seatIndex < 1 {
		seatIndex = 1
	}
	layout = NormalizeRoomLayout(layout)

	var x, z, faceYaw float64
	if layout == RoomLayoutSideBySide {
		row := (seatIndex - 1) / SeatsPerGroup
		slot := (seatIndex - 1) % SeatsPerGroup
		offsets := [SeatsPerGroup]float64{0, -1, 1, -2, 2, -3, 3}
		x = offsets[slot] * SideBySideSpacing
		z = SideBySideBaseZ + float64(row)*SideBySideRowStep
		faceYaw = math.Pi // Face -Z towards the shared screen
	} else {
		ring := (seatIndex - 1) / SeatsPerGroup
		slot := (seatIndex - 1) % SeatsPerGroup
		r := RoundBaseRadius + float64(ring)*RoundRingStep
		d := math.Sqrt2 / 2.0
		// 12 o'clock (0, -1) is reserved for "屏占 / Screen"; seats #1..#7 occupy the other 7 octants.
		unitDirs := [SeatsPerGroup][2]float64{
			{-1, 0}, // #1: 9 o'clock (left)
			{1, 0},  // #2: 3 o'clock (right)
			{0, 1},  // #3: 6 o'clock (bottom)
			{-d, d}, // #4: 7:30 (bottom-left)
			{d, d},  // #5: 4:30 (bottom-right)
			{-d, -d}, // #6: 10:30 (top-left)
			{d, -d},  // #7: 1:30 (top-right)
		}
		dir := unitDirs[slot]
		x = dir[0] * r
		z = dir[1] * r
		faceYaw = math.Atan2(-x, -z) // Face circle center (0, 0, 0)
	}

	halfYaw := faceYaw * 0.5
	return Transform{
		Pos: [3]float32{float32(x), 0, float32(z)},
		Rot: [4]float32{0, float32(math.Sin(halfYaw)), 0, float32(math.Cos(halfYaw))},
	}
}
