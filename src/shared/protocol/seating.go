package protocol

import "math"

// RoomLayoutType controls how player seats are arranged inside a room.
type RoomLayoutType uint8

const (
	// RoomLayoutRound (0) places seats around a circle (default radius 1.125m / diameter 2.25m) with 12 o'clock reserved for Screen.
	RoomLayoutRound RoomLayoutType = 0
	// RoomLayoutSideBySide (1) places seats in parallel rows facing -Z (Screen direction).
	RoomLayoutSideBySide RoomLayoutType = 1
)

const (
	DefaultRoundRadius float32 = 1.125 // 0.6x of 1.875m -> diameter 2.25m; 8-point chord ≈ 0.8610m
	MinRoundRadius     float32 = 0.6
	MaxRoundRadius     float32 = 5.0
	RoundBaseRadius            = float64(DefaultRoundRadius)
	RoundRingStep              = 1.50
	SideBySideSpacing          = 0.96
	SideBySideBaseZ            = 1.25
	SideBySideRowStep          = 1.20
	SeatsPerGroup              = 7
)

// NormalizeRoundRadius clamps custom round seating radii to [MinRoundRadius, MaxRoundRadius],
// returning DefaultRoundRadius when omitted (<= 0) or non-finite.
func NormalizeRoundRadius(r float32) float32 {
	if r <= 0 || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
		return DefaultRoundRadius
	}
	if r < MinRoundRadius {
		return MinRoundRadius
	}
	if r > MaxRoundRadius {
		return MaxRoundRadius
	}
	return r
}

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
// in the given room layout using DefaultRoundRadius. VRM models face +Z in local space.
func ComputeSeatTransform(layout RoomLayoutType, seatIndex int) Transform {
	return ComputeSeatTransformWithRadius(layout, seatIndex, DefaultRoundRadius)
}

// ComputeSeatTransformWithRadius computes the authoritative spawn/reset Transform for seatIndex (>= 1)
// using the specified base ring radius for RoomLayoutRound.
func ComputeSeatTransformWithRadius(layout RoomLayoutType, seatIndex int, roundRadius float32) Transform {
	if seatIndex < 1 {
		seatIndex = 1
	}
	layout = NormalizeRoomLayout(layout)
	baseRadius := float64(NormalizeRoundRadius(roundRadius))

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
		r := baseRadius + float64(ring)*RoundRingStep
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
