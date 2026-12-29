package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/png"
	"sync"
)

//go:embed radar/nordic-land.png
var landMask []byte

var radarLand = sync.OnceValues(func() (image.Image, error) {
	return png.Decode(bytes.NewReader(landMask))
})

const radarSize = 128

var radarPalette = color.Palette{
	color.RGBA{0x00, 0x00, 0x00, 255}, // outside
	color.RGBA{0x0B, 0x1B, 0x2B, 255}, // water
	color.RGBA{0x19, 0x36, 0x49, 255}, // shallows
	color.RGBA{0x29, 0x3E, 0x3F, 255}, // land
	color.RGBA{0x74, 0x91, 0x88, 255}, // shore
	color.RGBA{0x25, 0x5C, 0x9E, 255}, // drizzle
	color.RGBA{0x3D, 0x95, 0xE2, 255},
	color.RGBA{0x83, 0xED, 0xFF, 255},
	color.RGBA{0x54, 0xE4, 0xAD, 255},
	color.RGBA{0xFF, 0xD2, 0x60, 255},
	color.RGBA{0xFF, 0x74, 0x5E, 255},
	color.RGBA{0xF8, 0x7C, 0xC6, 255},
	color.RGBA{0x09, 0x13, 0x1C, 255}, // missing
	color.RGBA{0x34, 0x3C, 0x46, 255},
	color.RGBA{0xAD, 0xCF, 0xEF, 255}, // shore under rain
	color.RGBA{0xFF, 0xEB, 0xC4, 255},
}

func radarTerrain(land image.Image, cx, cy int) []uint8 {
	var tile [radarSize * radarSize]uint8
	isLand := func(x, y int) bool {
		r, _, _, _ := land.At(x, y).RGBA()
		return r != 0
	}
	for i := range tile {
		dx, dy := i%radarSize-radarSize/2, i/radarSize-radarSize/2
		if dx*dx+dy*dy >= (radarSize/2)*(radarSize/2) {
			continue
		}
		x, y := cx+dx, cy+dy
		dry := isLand(x, y)
		edge := isLand(x-1, y) != dry || isLand(x+1, y) != dry ||
			isLand(x, y-1) != dry || isLand(x, y+1) != dry
		switch {
		case dry && edge:
			tile[i] = 4
		case dry:
			tile[i] = 3
		case edge:
			tile[i] = 2
		default:
			tile[i] = 1
		}
	}
	return tile[:]
}

func radarColor(base uint8, rate float32, x, y int) uint8 {
	switch {
	case base == 0:
		return 0
	case rate < 0:
		if (x+y)%6 == 0 {
			return 13
		}
		return 12
	case rate < 0.05:
		return base
	case base == 4 && rate >= 4:
		return 15
	case base == 4:
		return 14
	case rate < 0.3:
		return 5
	case rate < 1:
		return 6
	case rate < 2:
		return 7
	case rate < 4:
		return 8
	case rate < 8:
		return 9
	case rate < 16:
		return 10
	default:
		return 11
	}
}

func renderRadar(data *radarData, cx, cy int) ([]byte, error) {
	land, err := radarLand()
	if err != nil {
		return nil, err
	}
	tile := radarTerrain(land, cx, cy)
	sheet := image.NewPaletted(image.Rect(0, 0, 3*radarSize, 3*radarSize), radarPalette)
	for frame, rain := range data.Rain {
		x0, y0 := frame%3*radarSize, frame/3*radarSize
		for i, base := range tile {
			x, y := i%radarSize, i/radarSize
			sheet.SetColorIndex(x0+x, y0+y, radarColor(base, rain[i], x, y))
		}
	}
	var out bytes.Buffer
	err = png.Encode(&out, sheet)
	return out.Bytes(), err
}
