package protocol

import (
	"math"
	"testing"
)

func distXZ(a, b [3]float32) float64 {
	return math.Hypot(float64(a[0]-b[0]), float64(a[2]-b[2]))
}

func quatForwardXZ(rot [4]float32) (float64, float64) {
	qx, qy, qz, qw := float64(rot[0]), float64(rot[1]), float64(rot[2]), float64(rot[3])
	yaw := math.Atan2(2*(qw*qy+qx*qz), 1-2*(qy*qy+qz*qz))
	return math.Sin(yaw), math.Cos(yaw)
}

func TestRoundSeatingGeometry(t *testing.T) {
	var seats [8]Transform
	for i := 1; i <= 7; i++ {
		seats[i] = ComputeSeatTransform(RoomLayoutRound, i)
	}

	// #1 and #2 sit at 9 o'clock (-1.125, 0) and 3 o'clock (+1.125, 0), diameter = 2.25m (0.6x of 3.75m)
	if d := distXZ(seats[1].Pos, seats[2].Pos); math.Abs(d-2.25) > 1e-4 {
		t.Fatalf("expected #1<->#2 diameter 2.25m, got %.6f", d)
	}
	if math.Abs(float64(seats[1].Pos[0])+1.125) > 1e-4 || math.Abs(float64(seats[2].Pos[0])-1.125) > 1e-4 {
		t.Fatalf("unexpected #1/#2 x positions: %+v %+v", seats[1].Pos, seats[2].Pos)
	}
	// #3 sits at 6 o'clock (0, 0, +1.125)
	if math.Abs(float64(seats[3].Pos[0])) > 1e-4 || math.Abs(float64(seats[3].Pos[2])-1.125) > 1e-4 {
		t.Fatalf("unexpected #3 position: %+v", seats[3].Pos)
	}

	// Adjacent chord length on 8-point circle (radius 1.125m) is 2*1.125*sin(22.5°) ≈ 0.8610m
	pairs := [][2]int{{1, 4}, {4, 3}, {3, 5}, {5, 2}, {1, 6}, {2, 7}}
	for _, pair := range pairs {
		d := distXZ(seats[pair[0]].Pos, seats[pair[1]].Pos)
		if math.Abs(d-0.8610) > 1e-3 {
			t.Fatalf("unexpected chord distance between #%d and #%d: %.6f", pair[0], pair[1], d)
		}
	}

	// Custom round radius normalization and seat computation
	if r := NormalizeRoundRadius(0); r != DefaultRoundRadius {
		t.Fatalf("expected NormalizeRoundRadius(0)=%.3f, got %.3f", DefaultRoundRadius, r)
	}
	if r := NormalizeRoundRadius(0.1); r != MinRoundRadius {
		t.Fatalf("expected NormalizeRoundRadius(0.1)=%.3f, got %.3f", MinRoundRadius, r)
	}
	if r := NormalizeRoundRadius(9.0); r != MaxRoundRadius {
		t.Fatalf("expected NormalizeRoundRadius(9.0)=%.3f, got %.3f", MaxRoundRadius, r)
	}
	custom1 := ComputeSeatTransformWithRadius(RoomLayoutRound, 1, 2.5)
	if math.Abs(float64(custom1.Pos[0])+2.5) > 1e-4 {
		t.Fatalf("expected custom radius #1 at x=-2.5, got %+v", custom1.Pos)
	}

	// Every seat #1~#7 must face center (0, 0, 0)
	for i := 1; i <= 7; i++ {
		fx, fz := quatForwardXZ(seats[i].Rot)
		r := math.Hypot(float64(seats[i].Pos[0]), float64(seats[i].Pos[2]))
		wantX := -float64(seats[i].Pos[0]) / r
		wantZ := -float64(seats[i].Pos[2]) / r
		if math.Abs(fx-wantX) > 1e-4 || math.Abs(fz-wantZ) > 1e-4 {
			t.Fatalf("seat #%d forward (%.4f, %.4f) does not face center (%.4f, %.4f)", i, fx, fz, wantX, wantZ)
		}
	}
}

func TestSideBySideSeatingGeometry(t *testing.T) {
	wantX := []float64{0, -0.96, 0.96, -1.92, 1.92, -2.88, 2.88}
	for i := 1; i <= 7; i++ {
		tf := ComputeSeatTransform(RoomLayoutSideBySide, i)
		if math.Abs(float64(tf.Pos[0])-wantX[i-1]) > 1e-4 {
			t.Fatalf("side-by-side seat #%d x=%.4f, want %.4f", i, tf.Pos[0], wantX[i-1])
		}
		if math.Abs(float64(tf.Pos[2])-1.25) > 1e-4 {
			t.Fatalf("side-by-side seat #%d z=%.4f, want 1.25", i, tf.Pos[2])
		}
		fx, fz := quatForwardXZ(tf.Rot)
		if math.Abs(fx) > 1e-4 || math.Abs(fz+1.0) > 1e-4 {
			t.Fatalf("side-by-side seat #%d forward (%.4f, %.4f), want (0, -1)", i, fx, fz)
		}
	}
}
