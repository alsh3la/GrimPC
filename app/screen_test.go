package main

import (
	"math"
	"testing"
)

// A made-up screen: washed out (gamma 1.8), and too blue.
func screenLight(step float64, c int) float64 {
	return math.Pow(step, 1.8) * [3]float64{0.8, 0.9, 1}[c]
}

func round() (list []Reading) {
	for i, s := range patchSteps {
		r := Reading{Index: i, Neutral: [3]float64{0.5, 1, 0.6}}
		for c := range r.RGB {
			r.RGB[c] = 500 + 9000*r.Neutral[c]*screenLight(float64(s)/255, c) // the room, and how the sensor sees
		}
		list = append(list, r)
	}
	return
}

func TestCorrects(t *testing.T) {
	points, white, err := fromReadings(round())
	if err != nil {
		t.Fatal(err)
	}
	if g := gammaOf(points[1]); math.Abs(g-1.8) > 0.01 {
		t.Fatal("gamma", g)
	}
	s := ScreenSetup{Points: points, White: white, Target: "2.2", Tint: 100, Strength: 100}
	r := s.ramp()
	for _, i := range []int{32, 64, 128, 200, 255} {
		x := float64(i) / 255
		var light [3]float64
		for c := range 3 {
			light[c] = screenLight(float64(r[c][i])/65535, c)
			if want := 0.8 * math.Pow(x, 2.2); math.Abs(light[c]-want) > 0.012 {
				t.Errorf("step %d color %d gives %.3f, not %.3f", i, c, light[c], want)
			}
		}
	}
	s.Strength = 0
	if !close2(s.ramp(), plainRamp()) {
		t.Fatal("strength 0 still changes something")
	}
}

func TestRampOnlyGoesUp(t *testing.T) {
	s := ScreenSetup{Points: [3][]Point{{{0.5, 0.6}, {0.6, 0.2}, {0.7, math.NaN()}}}, Target: "srgb", Strength: 100, Tint: 100, White: [3]float64{1, 0.1, 1}}
	r := s.ramp()
	for c := range r {
		for i := 1; i < 256; i++ {
			if r[c][i] < r[c][i-1] {
				t.Fatal(c, i)
			}
		}
	}
	if gains(s.White)[0] != 0.7 {
		t.Fatal(gains(s.White))
	}
}

func TestNoticesMovement(t *testing.T) {
	list := round()
	for c := range 3 {
		list[len(list)-1].RGB[c] *= 0.8
	}
	if _, _, err := fromReadings(list); err != errMoved {
		t.Fatal(err)
	}
	list = round()
	list[0] = list[1]
	if _, _, err := fromReadings(list); err != errDark {
		t.Fatal(err)
	}
}
