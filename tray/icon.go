package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
)

// The icon is three rising bars, drawn here so there are no binary assets.
// Its colour shows the tightest limit: green, amber from 80%, red from 100%,
// grey when the server cannot be read.

const iconSize = 64

var levelColor = map[Level]color.NRGBA{
	LevelUnknown: {0x8a, 0x8f, 0x99, 0xff},
	LevelOK:      {0x2f, 0xa8, 0x5a, 0xff},
	LevelWarn:    {0xe0, 0x9b, 0x1a, 0xff},
	LevelOver:    {0xe0, 0x3e, 0x3e, 0xff},
}

// glyph draws the bars in c on a transparent background.
func glyph(c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	const pad, gap = 6, 5
	w := (iconSize - 2*pad - 2*gap) / 3
	for i, h := range []int{22, 36, 52} {
		x0 := pad + i*(w+gap)
		for x := x0; x < x0+w; x++ {
			for y := iconSize - pad - h; y < iconSize-pad; y++ {
				img.SetNRGBA(x, y, c)
			}
		}
	}
	return img
}

func pngBytes(img image.Image) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// IconPNG is the icon for a level, as PNG.
func IconPNG(l Level) []byte { return pngBytes(glyph(levelColor[l])) }

// TemplatePNG is the black-on-transparent icon macOS recolours to suit the
// menu bar.
func TemplatePNG() []byte { return pngBytes(glyph(color.NRGBA{0, 0, 0, 0xff})) }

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
