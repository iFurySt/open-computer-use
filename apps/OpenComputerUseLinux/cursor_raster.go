package main

// Pure-Go rasterizer for the embedded official 252x252 software cursor sprite.
// Renders into a 126x126 premultiplied BGRA (little-endian ARGB8888) buffer
// with bilinear resampling, rotation around canvas center, motion/click squash,
// body lag offset, and fade alpha. Also derives a 1-bit XShape bounding mask
// for uncomposited X11 servers.

import (
	"bytes"
	_ "embed"
	"image"
	"image/png"
	"math"
	"sync"
)

//go:embed cursor_sprite.png
var embeddedCursorSpritePNG []byte

const (
	cursorWindowSize = 126
	// Measured from the 252x252 sprite's topmost-leftmost opaque tip pixel (119, 119)
	// in y-down coordinates at 2x scale -> (59.5, 59.5) in the 126x126 logical canvas.
	cursorTipAnchorX = 59.5
	cursorTipAnchorY = 59.5
)

type cursorGlyphRenderState struct {
	Rotation         float64
	CursorBodyOffset cursorVec
	ClickProgress    float64
	Opacity          float64 // 0..1 (1 = full opacity)
}

type cursorSprite struct {
	width  int
	height int
	// Premultiplied BGRA pixels ([B, G, R, A]) at source resolution (252x252).
	bgra []uint8
}

var (
	cursorSpriteOnce sync.Once
	loadedSprite     *cursorSprite
)

func officialCursorSprite() *cursorSprite {
	cursorSpriteOnce.Do(func() {
		img, err := png.Decode(bytes.NewReader(embeddedCursorSpritePNG))
		if err != nil {
			loadedSprite = synthesizeFallbackSprite()
			return
		}
		loadedSprite = spriteFromImage(img)
	})
	return loadedSprite
}

func spriteFromImage(img image.Image) *cursorSprite {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	bgra := make([]uint8, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r16, g16, b16, a16 := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			// image.Color.RGBA returns alpha-premultiplied 16-bit values.
			off := (y*w + x) * 4
			bgra[off] = uint8(b16 >> 8)
			bgra[off+1] = uint8(g16 >> 8)
			bgra[off+2] = uint8(r16 >> 8)
			bgra[off+3] = uint8(a16 >> 8)
		}
	}
	return &cursorSprite{width: w, height: h, bgra: bgra}
}

func synthesizeFallbackSprite() *cursorSprite {
	const size = cursorWindowSize * 2
	bgra := make([]uint8, size*size*4)
	// Simple anti-aliased arrow fallback if PNG decoding ever failed.
	for y := 118; y < 146; y++ {
		for x := 118; x < 146; x++ {
			dx, dy := x-118, y-118
			if dy <= dx*2 && dx <= dy*2 && dx+dy <= 26 {
				off := (y*size + x) * 4
				bgra[off], bgra[off+1], bgra[off+2], bgra[off+3] = 90, 92, 97, 250
			}
		}
	}
	return &cursorSprite{width: size, height: size, bgra: bgra}
}

// measureSpriteTip finds the top-leftmost opaque pixel in logical 126x126 y-down space.
func (s *cursorSprite) measureTip() cursorPoint {
	if s == nil || s.width == 0 || s.height == 0 {
		return cursorPoint{X: cursorTipAnchorX, Y: cursorTipAnchorY}
	}
	bestSum := s.width + s.height + 1
	bestX, bestY := -1, -1
	for y := 0; y < s.height; y++ {
		row := y * s.width * 4
		for x := 0; x < s.width; x++ {
			if s.bgra[row+x*4+3] >= 250 && x+y < bestSum {
				bestSum = x + y
				bestX, bestY = x, y
			}
		}
	}
	if bestX < 0 {
		return cursorPoint{X: cursorTipAnchorX, Y: cursorTipAnchorY}
	}
	scaleX := float64(cursorWindowSize) / float64(s.width)
	scaleY := float64(cursorWindowSize) / float64(s.height)
	return cursorPoint{X: float64(bestX) * scaleX, Y: float64(bestY) * scaleY}
}

// rasterizeCursorFrame renders the sprite into dst (cursorWindowSize*cursorWindowSize*4 bytes
// of premultiplied BGRA). If premulAlpha is false (for 24-bit uncomposited X11 fallback),
// pixels are un-premultiplied over a subtle neutral backdrop inside the shaped region.
func rasterizeCursorFrame(dst []byte, state cursorGlyphRenderState, premulAlpha bool) {
	const size = cursorWindowSize
	if len(dst) < size*size*4 {
		return
	}
	clear(dst[:size*size*4])

	sprite := officialCursorSprite()
	if sprite == nil || sprite.width == 0 || sprite.height == 0 {
		return
	}

	opacity := state.Opacity
	if opacity <= 0 {
		return
	}
	if opacity > 1 {
		opacity = 1
	}

	// Match macOS SoftwareCursorGlyphRenderer.drawReferenceImage transform:
	//   translate(mid + bodyOffset) -> rotate(rotation) -> scale(1 - motionComp - pulseComp, 1 + pulseComp*0.4)
	motionComp := math.Min(math.Hypot(state.CursorBodyOffset.DX, state.CursorBodyOffset.DY)*0.008, 0.018)
	pulseComp := clampFloat(state.ClickProgress, 0, 1) * 0.03
	scaleX := 1 - motionComp - pulseComp
	scaleY := 1 + pulseComp*0.4
	if scaleX < 0.2 {
		scaleX = 0.2
	}
	if scaleY < 0.2 {
		scaleY = 0.2
	}

	// Map logical destination (x, y) -> source sprite pixel (sx, sy) via inverse affine transform.
	mid := float64(size) * 0.5
	cx := mid + state.CursorBodyOffset.DX
	cy := mid + state.CursorBodyOffset.DY
	cosR := math.Cos(-state.Rotation)
	sinR := math.Sin(-state.Rotation)
	invSX := float64(sprite.width) / (float64(size) * scaleX)
	invSY := float64(sprite.height) / (float64(size) * scaleY)
	srcMidX := float64(sprite.width) * 0.5
	srcMidY := float64(sprite.height) * 0.5

	// Incremental step per destination column (+1 in x) and row (+1 in y).
	dSrcXdx := cosR * invSX
	dSrcYdx := sinR * invSY
	dSrcXdy := -sinR * invSX
	dSrcYdy := cosR * invSY

	sw := sprite.width
	sh := sprite.height
	src := sprite.bgra
	maxSX := float64(sw - 1)
	maxSY := float64(sh - 1)

	for y := 0; y < size; y++ {
		dy := (float64(y) + 0.5) - cy
		dx0 := 0.5 - cx
		sx := dx0*dSrcXdx + dy*dSrcXdy + srcMidX - 0.5
		sy := dx0*dSrcYdx + dy*dSrcYdy + srcMidY - 0.5
		rowOff := y * size * 4

		for x := 0; x < size; x++ {
			if sx >= 0 && sx < maxSX && sy >= 0 && sy < maxSY {
				x0 := int(sx)
				y0 := int(sy)
				fx := sx - float64(x0)
				fy := sy - float64(y0)
				omx := 1 - fx
				omy := 1 - fy
				w00 := omx * omy
				w10 := fx * omy
				w01 := omx * fy
				w11 := fx * fy

				i00 := (y0*sw + x0) * 4
				i10 := i00 + 4
				i01 := i00 + sw*4
				i11 := i01 + 4

				a := float64(src[i00+3])*w00 + float64(src[i10+3])*w10 + float64(src[i01+3])*w01 + float64(src[i11+3])*w11
				if a >= 0.5 {
					b := float64(src[i00])*w00 + float64(src[i10])*w10 + float64(src[i01])*w01 + float64(src[i11])*w11
					g := float64(src[i00+1])*w00 + float64(src[i10+1])*w10 + float64(src[i01+1])*w01 + float64(src[i11+1])*w11
					r := float64(src[i00+2])*w00 + float64(src[i10+2])*w10 + float64(src[i01+2])*w01 + float64(src[i11+2])*w11

					o := rowOff + x*4
					if premulAlpha {
						dst[o] = clampByte(b * opacity)
						dst[o+1] = clampByte(g * opacity)
						dst[o+2] = clampByte(r * opacity)
						dst[o+3] = clampByte(a * opacity)
					} else {
						// Uncomposited 24-bit X11: un-premultiply so edges stay crisp inside the XShape mask.
						invA := 255.0 / math.Max(a, 1)
						dst[o] = clampByte(b * invA)
						dst[o+1] = clampByte(g * invA)
						dst[o+2] = clampByte(r * invA)
						dst[o+3] = clampByte(a * opacity)
					}
				}
			}
			sx += dSrcXdx
			sy += dSrcYdx
		}
	}
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}
