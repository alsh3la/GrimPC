package main

import (
	"errors"
	"math"
	"sort"
)

/* Screen calibration. Measured points say how much light each step of each color really gives (0..1 of its most).
   From them comes a table the graphics card sends every color through, so the light follows the wanted curve. */

type Point struct {
	Step  float64 `json:"step"`  // 0..1, what the PC sends
	Light float64 `json:"light"` // 0..1, what the screen gives
}

type Ramp [3][256]uint16

type ScreenSetup struct {
	Screen   string     `json:"screen"` // \\.\DISPLAY1
	Name     string     `json:"name"`
	On       bool       `json:"on"`
	How      string     `json:"how"` // camera or eye
	Points   [3][]Point `json:"points"`
	White    [3]float64 `json:"white"`    // measured white against real white; the most is 1
	Target   string     `json:"target"`   // 2.2, 2.4 or srgb
	Tint     int        `json:"tint"`     // how much of the white correction, 0..100
	Strength int        `json:"strength"` // of all of it, 0..100
	Measured string     `json:"measured,omitempty"`
}

func wantedLight(target string, x float64) float64 {
	switch target {
	case "2.4":
		return math.Pow(x, 2.4)
	case "srgb":
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return math.Pow(x, 2.2)
}

// tidyPoints sorts, adds the ends, and makes the light only ever go up: a little noise must not fold the curve.
func tidyPoints(in []Point) []Point {
	list := []Point{{0, 0}, {1, 1}}
	for _, p := range in {
		if p.Step > 0 && p.Step < 1 && !math.IsNaN(p.Light) {
			list = append(list, Point{p.Step, min(1, max(0, p.Light))})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Step < list[j].Step })
	for i := 1; i < len(list); i++ {
		list[i].Light = max(list[i].Light, list[i-1].Light)
	}
	return list
}

// stepFor finds the step that gives this much light. In between points it goes straight in lightness, not in light.
func stepFor(list []Point, light float64) float64 {
	seen := func(l float64) float64 { return math.Pow(l, 1/2.2) }
	for i := 1; i < len(list); i++ {
		a, b := list[i-1], list[i]
		if light <= b.Light {
			if b.Light == a.Light {
				return a.Step
			}
			return a.Step + (b.Step-a.Step)*(seen(light)-seen(a.Light))/(seen(b.Light)-seen(a.Light))
		}
	}
	return 1
}

func (s ScreenSetup) ramp() Ramp {
	var out Ramp
	k := float64(min(100, max(0, s.Strength))) / 100
	tint := float64(min(100, max(0, s.Tint))) / 100
	gain := gains(s.White)
	for c := range out {
		list := tidyPoints(s.Points[c])
		none := len(s.Points[c]) == 0
		g := 1 - (1-gain[c])*tint
		last := 0.0
		for i := range out[c] {
			x := float64(i) / 255
			y := x
			if none {
				y = math.Pow(wantedLight(s.Target, x)*g, 1/2.2)
			} else {
				y = stepFor(list, wantedLight(s.Target, x)*g)
			}
			y = max(last, x+(y-x)*k)
			last = y
			out[c][i] = uint16(math.Round(min(1, y) * 65535))
		}
	}
	return out
}

// gains turns the measured white into how much of each color to keep. Never below 70%: more than that is a wrong
// measurement or a broken screen, and would cost too much light.
func gains(white [3]float64) [3]float64 {
	out := [3]float64{1, 1, 1}
	low := 0.0
	for _, w := range white {
		if w <= 0 {
			return out
		}
		if low == 0 || w < low {
			low = w
		}
	}
	for c, w := range white {
		out[c] = max(0.7, low/w)
	}
	return out
}

func plainRamp() (r Ramp) {
	for c := range r {
		for i := range r[c] {
			r[c][i] = uint16(i * 257)
		}
	}
	return
}

func close2(a, b Ramp) bool {
	for c := range a {
		for i := range a[c] {
			if d := int(a[c][i]) - int(b[c][i]); d > 300 || d < -300 { // drivers round
				return false
			}
		}
	}
	return true
}

/* Reading with the iPhone: the PC shows a patch, the phone says how much light its sensor got from it. */

var patchSteps = []int{255, 0, 12, 24, 36, 48, 64, 80, 96, 112, 128, 144, 160, 176, 192, 208, 224, 240, 255}

type Reading struct {
	Index   int        `json:"index"`
	RGB     [3]float64 `json:"rgb"`     // sensor values, straight from the sensor
	Neutral [3]float64 `json:"neutral"` // what real white (D65) gives on this sensor; zeros when unknown
}

var (
	errMoved  = errors.New("The phone or the light in the room moved while measuring. Lean the phone on something and try again.")
	errDark   = errors.New("The camera hardly saw the screen. Point it at the middle of the patch, a hand's width away.")
	errBright = errors.New("The picture was too bright to measure. Try again a little further away.")
)

// fromReadings makes the points and the white out of one full round.
func fromReadings(list []Reading) (points [3][]Point, white [3]float64, err error) {
	if len(list) != len(patchSteps) {
		return points, white, errors.New("Not every patch was measured.")
	}
	first, black, last := list[0], list[1], list[len(list)-1]
	for c := range 3 {
		span := first.RGB[c] - black.RGB[c]
		if span <= 0 || first.RGB[c] < black.RGB[c]*1.5 {
			return points, white, errDark
		}
		if again := last.RGB[c] - black.RGB[c]; math.Abs(again/span-1) > 0.06 {
			return points, white, errMoved
		}
	}
	for c := range 3 {
		top := (first.RGB[c]+last.RGB[c])/2 - black.RGB[c]
		for i := 2; i < len(list)-1; i++ {
			light := (list[i].RGB[c] - black.RGB[c]) / top
			if light > 1.05 {
				return points, white, errBright
			}
			points[c] = append(points[c], Point{float64(patchSteps[i]) / 255, light})
		}
		if n := first.Neutral[c]; n > 0 {
			white[c] = top / n
		}
	}
	if most := max(white[0], white[1], white[2]); most > 0 && white[0] > 0 && white[1] > 0 && white[2] > 0 {
		for c := range white {
			white[c] /= most
		}
	} else {
		white = [3]float64{}
	}
	return points, white, nil
}

// gammaOf says in one number how a screen behaves: 2.2 is right, lower looks washed out, higher too dark.
func gammaOf(points []Point) float64 {
	sum, n := 0.0, 0.0
	for _, p := range points {
		if p.Step > 0.2 && p.Step < 0.9 && p.Light > 0 && p.Light < 1 {
			sum += math.Log(p.Light) / math.Log(p.Step)
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / n
}
