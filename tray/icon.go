package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// The icon is dashd's mark, a lowercase d whose bowl is a gauge, drawn here
// so there are no binary assets. The gauge's arc fills to the tightest
// limit's percentage and takes its colour: green, amber from 80%, red from
// 100%, grey when the server cannot be read. The needle points at the end of
// the fill.
//
// Shapes are in the mark's 64-unit design space, which is also the icon's
// size in pixels; each pixel is supersampled for smooth edges.

const iconSize = 64

var levelColor = map[Level]color.NRGBA{
	LevelUnknown: {0x8a, 0x8f, 0x99, 0xff},
	LevelOK:      {0x2f, 0xbf, 0x71, 0xff},
	LevelWarn:    {0xf5, 0xa5, 0x24, 0xff},
	LevelOver:    {0xf0, 0x52, 0x4a, 0xff},
}

var (
	tileColor = color.NRGBA{0x11, 0x13, 0x18, 0xff}
	inkColor  = color.NRGBA{0xec, 0xef, 0xf4, 0xff}
)

// The gauge: centre, radius and stroke of the bowl, and the meter's span,
// clockwise from the lower left (angles in degrees, y pointing down).
const (
	gaugeX, gaugeY, gaugeR, gaugeStroke = 27.0, 38.0, 15.0, 8.0
	meterStart, meterSweep              = 135.0, 270.0
	// brandFill is the fill when there is no percentage to show.
	brandFill = 0.85
)

// mark is what covers one point of the design: 0 nothing, or the part.
type part int

const (
	partNone part = iota
	partTrack
	partArc
	partInk
)

func segDist(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := ((px-ax)*dx + (py-ay)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

// shape reports which part of the mark covers (x, y), for a meter filled to
// fill (0-1).
func shape(x, y, fill float64) part {
	// The stem, a capsule.
	if segDist(x, y, 49, 11, 49, 53) <= 5 {
		return partInk
	}
	// The needle, from the centre towards the end of the fill.
	end := (meterStart + meterSweep*fill) * math.Pi / 180
	// It stops short of the ring, so the bowl never reads as an e.
	nx, ny := gaugeX+7.5*math.Cos(end), gaugeY+7.5*math.Sin(end)
	if segDist(x, y, gaugeX, gaugeY, nx, ny) <= 2 || math.Hypot(x-gaugeX, y-gaugeY) <= 3.5 {
		return partInk
	}
	dx, dy := x-gaugeX, y-gaugeY
	d := math.Hypot(dx, dy)
	half := gaugeStroke / 2
	if fill > 0 {
		// Round caps at both ends of the arc.
		start := meterStart * math.Pi / 180
		for _, a := range []float64{start, end} {
			if math.Hypot(x-(gaugeX+gaugeR*math.Cos(a)), y-(gaugeY+gaugeR*math.Sin(a))) <= half {
				return partArc
			}
		}
	}
	if math.Abs(d-gaugeR) > half {
		return partNone
	}
	ang := math.Atan2(dy, dx) * 180 / math.Pi
	along := math.Mod(ang-meterStart+720, 360)
	if along <= meterSweep*fill {
		return partArc
	}
	return partTrack
}

// inTile reports whether (x, y) is inside the rounded background square.
func inTile(x, y float64) bool {
	const r = 14.0
	cx := math.Max(r, math.Min(iconSize-r, x))
	cy := math.Max(r, math.Min(iconSize-r, y))
	return math.Hypot(x-cx, y-cy) <= r
}

// draw renders the mark. With tile it sits on the dark rounded square in
// light ink; without, it is a single-colour template glyph.
func draw(arc color.NRGBA, fill float64, tile bool) *image.NRGBA {
	fill = math.Max(0, math.Min(1, fill))
	img := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	const ss = 4
	ink, track := inkColor, inkColor
	track.A = 0x48
	if !tile {
		ink, track = arc, arc
		track.A = 0x50
	}
	for py := range iconSize {
		for px := range iconSize {
			var r, g, b, a float64
			for sy := range ss {
				for sx := range ss {
					x, y := float64(px)+(float64(sx)+0.5)/ss, float64(py)+(float64(sy)+0.5)/ss
					var c color.NRGBA
					switch shape(x, y, fill) {
					case partInk:
						c = ink
					case partArc:
						c = arc
					case partTrack:
						c = track
					}
					if tile && inTile(x, y) {
						c = over(c, tileColor)
					}
					fa := float64(c.A) / 255
					r, g, b, a = r+float64(c.R)*fa, g+float64(c.G)*fa, b+float64(c.B)*fa, a+fa
				}
			}
			if a == 0 {
				continue
			}
			img.SetNRGBA(px, py, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(a / (ss * ss) * 255)})
		}
	}
	return img
}

// over composites c over an opaque background.
func over(c, bg color.NRGBA) color.NRGBA {
	a := float64(c.A) / 255
	mix := func(f, b uint8) uint8 { return uint8(float64(f)*a + float64(b)*(1-a)) }
	return color.NRGBA{mix(c.R, bg.R), mix(c.G, bg.G), mix(c.B, bg.B), 0xff}
}

func pngBytes(img image.Image) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// meterFill is how full the gauge is drawn for a status.
func meterFill(s Status) float64 {
	if !s.HasPct {
		return brandFill
	}
	return s.Percent / 100
}

// IconPNG is the full-colour icon for a status, as PNG.
func IconPNG(s Status) []byte { return pngBytes(draw(levelColor[s.Level()], meterFill(s), true)) }

// TemplatePNG is the black-on-transparent icon macOS recolours to suit the
// menu bar.
func TemplatePNG(s Status) []byte {
	return pngBytes(draw(color.NRGBA{0, 0, 0, 0xff}, meterFill(s), false))
}

// ICO wraps a PNG in an .ico container, which is what Windows wants for a
// notification-area icon. Windows Vista and later read PNG-compressed icons.
func ICO(pngData []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, struct{ Reserved, Type, Count uint16 }{0, 1, 1})
	_ = binary.Write(&b, binary.LittleEndian, struct {
		W, H, Colors, Reserved uint8
		Planes, Bits           uint16
		Size, Offset           uint32
	}{iconSize, iconSize, 0, 0, 1, 32, uint32(len(pngData)), 6 + 16})
	b.Write(pngData)
	return b.Bytes()
}
