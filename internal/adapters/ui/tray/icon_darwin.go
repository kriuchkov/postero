//go:build darwin && cgo

package tray

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// Menu bar template icon geometry. A status item slot is ~22pt, so the image is
// drawn at @2x for retina and masked by its alpha channel — macOS ignores the
// colour and recolours the shape for the current appearance.
//
// The shape mirrors the Postero logo: an envelope outline whose flap is drawn
// as a shell prompt ">", plus the block cursor.
const (
	iconSize = 44

	// A filled silhouette, not an outline: neighbouring status items (Wi-Fi,
	// battery, cloud clients) are solid shapes, and a thin outline reads as
	// lighter than everything around it.
	envelopeLeft   = 5.0
	envelopeTop    = 5.0
	envelopeRight  = 39.0
	envelopeBottom = 39.0
	envelopeRadius = 8.5

	// The mark is carved back out of the fill, so it stays visible at 22pt.
	carveStroke = 4.2

	cursorLeft   = 25.5
	cursorTop    = 18.5
	cursorRight  = 32.5
	cursorBottom = 25.5
)

// trayIconPNG renders the monochrome Postero mark used as the menu bar icon.
// Drawn pixels are black with coverage-based alpha, which is what gives the
// diagonal strokes smooth edges at this size.
func trayIconPNG() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))

	plot := func(x, y int, coverage float64) {
		if x < 0 || y < 0 || x >= iconSize || y >= iconSize {
			return
		}
		alpha := uint8(math.Max(0, math.Min(1, coverage)) * 255)
		if alpha <= img.NRGBAAt(x, y).A {
			return
		}
		img.SetNRGBA(x, y, color.NRGBA{A: alpha})
	}

	carve := func(x, y int, coverage float64) {
		if x < 0 || y < 0 || x >= iconSize || y >= iconSize {
			return
		}
		cut := uint8(math.Max(0, math.Min(1, coverage)) * 255)
		if current := img.NRGBAAt(x, y).A; cut < current {
			img.SetNRGBA(x, y, color.NRGBA{A: current - cut})
		} else {
			img.SetNRGBA(x, y, color.NRGBA{})
		}
	}

	fillRoundedRect(plot, envelopeLeft, envelopeTop, envelopeRight, envelopeBottom, envelopeRadius)
	// The flap as a shell prompt ">": two strokes cut out of the fill.
	drawSegment(carve, 12.5, 14.5, 20.5, 22.0, carveStroke)
	drawSegment(carve, 20.5, 22.0, 12.5, 29.5, carveStroke)
	// The blinking-cursor block from the logo, also knocked out.
	fillRect(carve, cursorLeft, cursorTop, cursorRight, cursorBottom)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		// Encoding an in-memory RGBA image cannot fail; an empty icon would
		// still leave a clickable (if invisible) status item.
		return nil
	}
	return buf.Bytes()
}

// fillRoundedRect fills a rounded rectangle by testing every pixel against its
// signed distance field — smoother than stitching four arcs and four lines.
func fillRoundedRect(plot func(int, int, float64), left, top, right, bottom, radius float64) {
	halfW, halfH := (right-left)/2, (bottom-top)/2
	cx, cy := left+halfW, top+halfH

	for y := range iconSize {
		for x := range iconSize {
			px, py := float64(x)+0.5, float64(y)+0.5
			dx := math.Abs(px-cx) - (halfW - radius)
			dy := math.Abs(py-cy) - (halfH - radius)
			outside := math.Hypot(math.Max(dx, 0), math.Max(dy, 0))
			inside := math.Min(math.Max(dx, dy), 0)
			plot(x, y, coverage(outside+inside-radius))
		}
	}
}

// drawSegment strokes a line with round caps, again via distance to the
// segment, so joins between the two prompt strokes stay clean.
func drawSegment(plot func(int, int, float64), x1, y1, x2, y2, stroke float64) {
	half := stroke / 2
	minX, maxX := bounds(x1, x2, half)
	minY, maxY := bounds(y1, y2, half)

	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			plot(x, y, coverage(distanceToSegment(px, py, x1, y1, x2, y2)-half))
		}
	}
}

func fillRect(plot func(int, int, float64), left, top, right, bottom float64) {
	for y := int(top); y <= int(bottom); y++ {
		for x := int(left); x <= int(right); x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			if px < left || px > right || py < top || py > bottom {
				continue
			}
			plot(x, y, 1)
		}
	}
}

// coverage turns a signed distance into an alpha value, feathering one pixel
// around the edge so strokes are antialiased rather than jagged.
func coverage(distance float64) float64 {
	const feather = 0.6
	return math.Max(0, math.Min(1, 0.5-distance/feather))
}

func distanceToSegment(px, py, x1, y1, x2, y2 float64) float64 {
	dx, dy := x2-x1, y2-y1
	lengthSq := dx*dx + dy*dy
	if lengthSq == 0 {
		return math.Hypot(px-x1, py-y1)
	}
	t := math.Max(0, math.Min(1, ((px-x1)*dx+(py-y1)*dy)/lengthSq))
	return math.Hypot(px-(x1+t*dx), py-(y1+t*dy))
}

func bounds(a, b, pad float64) (int, int) {
	low := int(math.Floor(math.Min(a, b) - pad - 1))
	high := int(math.Ceil(math.Max(a, b) + pad + 1))
	return max(low, 0), min(high, iconSize-1)
}
