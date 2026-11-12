//go:build darwin && cgo

package tray

import (
	"bytes"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTrayIconIsAValidTemplateImage: macOS masks a template icon by its alpha
// channel, so the image must decode, be square at the retina size, and have
// both drawn and transparent pixels — an all-opaque or all-empty image renders
// as a black box or as nothing at all.
func TestTrayIconIsAValidTemplateImage(t *testing.T) {
	t.Parallel()

	data := trayIconPNG()
	require.NotEmpty(t, data)

	img, err := png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	assert.Equal(t, iconSize, img.Bounds().Dx())
	assert.Equal(t, iconSize, img.Bounds().Dy())

	drawn, padding, carved := 0, 0, 0
	for y := range iconSize {
		for x := range iconSize {
			_, _, _, alpha := img.At(x, y).RGBA()
			inside := float64(x) > envelopeLeft+2 && float64(x) < envelopeRight-2 &&
				float64(y) > envelopeTop+2 && float64(y) < envelopeBottom-2
			switch {
			case alpha > 0:
				drawn++
			case inside:
				carved++
			default:
				padding++
			}
		}
	}
	assert.Positive(t, drawn, "the icon must draw something")
	assert.Positive(t, padding, "the mark must not touch the edges of the slot")
	assert.Positive(t, carved, "the prompt and cursor are knocked out of the fill, not painted over it")
}
