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

const (
	radarSize = 128
	frameSize = 256
)

const (
	sea = iota
	shelf
	shallows
	shoreInk
	shoreline
	coast
	inland
	missing
	hatch
	ink
	rainShadow
	rainRim
	drizzle
	lightRain
	rainBlue
	rainMint
	rainGold
	rainCoral
	rainPink
	wetShore
	stormShore
)

func swatch(rgb uint32) color.Color {
	return color.RGBA{byte(rgb >> 16), byte(rgb >> 8), byte(rgb), 255}
}

var radarPalette = color.Palette{
	sea: swatch(0x08192A), shelf: swatch(0x102B46), shallows: swatch(0x1B435C),
	shoreInk: swatch(0x07121E), shoreline: swatch(0x91C3AD),
	coast: swatch(0x466960), inland: swatch(0x2E5050),
	missing: swatch(0x0B121B), hatch: swatch(0x343C46),
	ink: swatch(0x050914), rainShadow: swatch(0x122F7A), rainRim: swatch(0x569AFE),
	drizzle: swatch(0x2555BA), lightRain: swatch(0x34B6FE), rainBlue: swatch(0x7FE9FF),
	rainMint: swatch(0x60E4AE), rainGold: swatch(0xFFDC67), rainCoral: swatch(0xFF745E),
	rainPink: swatch(0xFA7CCC), wetShore: swatch(0xB6CFED), stormShore: swatch(0xFFEDBE),
}

// A separable binomial filter rounds the one-kilometre grid. Missing samples
// contribute neither precipitation nor dry cells to the local mean.
func smoothRadar(src []float32) []float32 {
	return smoothRows(smoothRows(src))
}

// Transpose the result so the second pass filters the other axis.
func smoothRows(src []float32) []float32 {
	weights := [...]float32{1, 6, 15, 20, 15, 6, 1}
	const radius = len(weights) / 2
	dst := make([]float32, len(src))
	for i, v := range src {
		x, y := i%radarSize, i/radarSize
		out := x*radarSize + y
		if v < 0 {
			dst[out] = -1
			continue
		}
		var sum, n float32
		for k, w := range weights {
			dx := k - radius
			if x+dx >= 0 && x+dx < radarSize && src[i+dx] >= 0 {
				sum += w * src[i+dx]
				n += w
			}
		}
		dst[out] = sum / n
	}
	return dst
}

func interpolateRadar(field []float32, x, y int) float32 {
	const scale = float32(radarSize) / frameSize
	u, v := float32(x)*scale, float32(y)*scale
	i, j := int(u), int(v)
	dx, dy := u-float32(i), v-float32(j)
	ix, jy := min(i+1, radarSize-1), min(j+1, radarSize-1)
	a, b := field[j*radarSize+i], field[j*radarSize+ix]
	c, d := field[jy*radarSize+i], field[jy*radarSize+ix]
	if min(a, b, c, d) < 0 {
		return field[min(int(v+0.5), radarSize-1)*radarSize+min(int(u+0.5), radarSize-1)]
	}
	return (a+dx*(b-a))*(1-dy) + (c+dx*(d-c))*dy
}

func radarTerrain(land image.Image, cx, cy int) []uint8 {
	cells := make([]float32, radarSize*radarSize)
	for i := range cells {
		r, _, _, _ := land.At(cx+i%radarSize-radarSize/2, cy+i/radarSize-radarSize/2).RGBA()
		if r != 0 {
			cells[i] = 1
		}
	}
	surface := smoothRadar(cells)
	for i, v := range cells {
		surface[i] = 0.9*surface[i] + 0.1*v
	}
	tile := make([]uint8, frameSize*frameSize)
	for i := range tile {
		level := interpolateRadar(surface, i%frameSize, i/frameSize)
		switch {
		case level < 0.01:
			tile[i] = sea
		case level < 0.08:
			tile[i] = shelf
		case level < 0.5:
			tile[i] = shallows
		case level < 0.91:
			tile[i] = coast
		default:
			tile[i] = inland
		}
	}
	for i, base := range tile {
		l, r, u, d := neighbors(tile, i%frameSize, i/frameSize)
		if base >= shoreline && min(l, r, u, d) < shoreline {
			tile[i] = shoreline
		}
		if base < shoreline && max(l, r, u, d) >= shoreline {
			tile[i] = shoreInk
		}
	}
	return tile
}

func neighbors(pix []uint8, x, y int) (left, right, above, below uint8) {
	left = pix[max(x-1, 0)+y*frameSize]
	right = pix[min(x+1, frameSize-1)+y*frameSize]
	above = pix[x+max(y-1, 0)*frameSize]
	below = pix[x+min(y+1, frameSize-1)*frameSize]
	return
}

func rainBand(rate float32) uint8 {
	switch {
	case rate < 0:
		return missing
	case rate < 0.05:
		return 0
	case rate < 0.3:
		return drizzle
	case rate < 1:
		return lightRain
	case rate < 2:
		return rainBlue
	case rate < 4:
		return rainMint
	case rate < 8:
		return rainGold
	case rate < 16:
		return rainCoral
	default:
		return rainPink
	}
}

func radarBands(rain []float32) []uint8 {
	surface := smoothRadar(rain)
	for i, rate := range rain {
		if rate >= 2 {
			surface[i] = max(rate, surface[i])
		}
	}
	bands := make([]byte, frameSize*frameSize)
	for i := range bands {
		bands[i] = rainBand(interpolateRadar(surface, i%frameSize, i/frameSize))
	}
	return bands
}

func radarColor(base uint8, bands []uint8, x, y int) uint8 {
	i := x + y*frameSize
	band := bands[i]
	if band == missing {
		if (x+y)%11 < 2 {
			return hatch
		}
		return missing
	}
	left, right, above, below := neighbors(bands, x, y)
	if band == 0 {
		if max(left, right, above, below) >= drizzle {
			return ink
		}
		return base
	}
	if base == shoreline {
		if band >= rainGold {
			return stormShore
		}
		return wetShore
	}
	if band == drizzle {
		if (above == 0 || left == 0 || (y >= 2 && bands[i-2*frameSize] == 0)) && below != 0 {
			return rainRim
		}
		if below == 0 || right == 0 || (y < frameSize-2 && bands[i+2*frameSize] == 0) {
			return rainShadow
		}
	}
	return band
}

func renderRadar(data *radarData, cx, cy int) ([]byte, error) {
	land, err := radarLand()
	if err != nil {
		return nil, err
	}
	tile := radarTerrain(land, cx, cy)
	sheet := image.NewPaletted(image.Rect(0, 0, 3*frameSize, 3*frameSize), radarPalette)
	for frame, rain := range data.Rain {
		bands := radarBands(rain)
		x0, y0 := frame%3*frameSize, frame/3*frameSize
		for i, base := range tile {
			x, y := i%frameSize, i/frameSize
			dx, dy := x-frameSize/2, y-frameSize/2
			if dx*dx+dy*dy > (frameSize/2+2)*(frameSize/2+2) {
				continue
			}
			sheet.SetColorIndex(x0+x, y0+y, radarColor(base, bands, x, y))
		}
	}
	var out bytes.Buffer
	err = png.Encode(&out, sheet)
	return out.Bytes(), err
}
