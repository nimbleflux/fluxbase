//go:build vips

package storage

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// encodeTestPNG renders a w x h gradient as PNG: real structure to resize, and
// a format every libvips build can load.
func encodeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{
				R: uint8(x * 255 / w),
				G: uint8(y * 255 / h),
				B: uint8((x + y) * 255 / (w + h)),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// decodeDims reads the dimensions of an encoded image without decoding pixels.
func decodeDims(t *testing.T, contentType string, data []byte) (int, int) {
	t.Helper()
	var (
		cfg image.Config
		err error
	)
	switch contentType {
	case "image/jpeg":
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
	case "image/png":
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
	}
	require.NoError(t, err, "output must be a decodable %s", contentType)
	return cfg.Width, cfg.Height
}

// These are the only tests that push a real image through libvips. The rest of
// the vips build checks option parsing and dimension math, which is how a
// transform pipeline that never ran (unrecognised content type) went unnoticed.
func TestImageTransformer_Transform_RealImages(t *testing.T) {
	InitVips()
	require.True(t, VipsAvailable())

	// Requested dimensions are rounded to the transformer's bucket size (50px
	// by default) so that nearby requests share a cache entry.
	require.Equal(t, 300, BucketDimension(320, DefaultBucketSize))
	require.Equal(t, 200, BucketDimension(200, DefaultBucketSize))

	tests := []struct {
		name     string
		tr       *ImageTransformer
		opts     TransformOptions
		wantType string
		wantW    int
		wantH    int
	}{
		{
			name: "cover with both dimensions scales then center-crops to the bucketed size",
			tr:   NewImageTransformer(4096, 4096),
			opts: TransformOptions{Width: 320, Height: 200, Format: "jpeg", Quality: 80, Fit: FitCover},
			// 640x480 at scale 300/640 is 300x225; the excess 25 rows are cropped.
			wantType: "image/jpeg", wantW: 300, wantH: 200,
		},
		{
			name:     "single axis keeps the aspect ratio",
			tr:       NewImageTransformer(4096, 4096),
			opts:     TransformOptions{Width: 300},
			wantType: "image/png", wantW: 300, wantH: 225,
		},
		{
			name: "contain fits inside the box on the bucketed size",
			tr:   NewImageTransformer(4096, 4096),
			opts: TransformOptions{Width: 300, Height: 200, Fit: FitContain},
			// scale = min(300/640, 200/480) = 0.4167 -> 267x200.
			wantType: "image/png", wantW: 267, wantH: 200,
		},
		{
			name: "fill stretches each axis to the exact target",
			tr:   NewImageTransformer(4096, 4096),
			opts: TransformOptions{Width: 300, Height: 200, Fit: FitFill},
			// 4:3 forced into 3:2: no crop, no letterbox. Regression: fill used
			// to scale by width only and return a 300x225 image.
			wantType: "image/png", wantW: 300, wantH: 200,
		},
		{
			name:     "bucket size 1 honours exact dimensions",
			tr:       NewImageTransformerWithOptions(TransformerOptions{MaxWidth: 4096, MaxHeight: 4096, BucketSize: 1}),
			opts:     TransformOptions{Width: 320, Height: 200, Fit: FitCover},
			wantType: "image/png", wantW: 320, wantH: 200,
		},
		{
			name:     "webp output",
			tr:       NewImageTransformer(4096, 4096),
			opts:     TransformOptions{Width: 100, Format: "webp", Quality: 80},
			wantType: "image/webp", wantW: 100, wantH: 75,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := encodeTestPNG(t, 640, 480)
			result, err := tt.tr.Transform(bytes.NewReader(source), "image/png", &tt.opts)
			require.NoError(t, err)
			require.NotNil(t, result)

			assert.Equal(t, tt.wantType, result.ContentType)
			assert.Equal(t, tt.wantW, result.Width)
			assert.Equal(t, tt.wantH, result.Height)
			if tt.wantType != "image/webp" { // webp: trust libvips's own reported size
				w, h := decodeDims(t, tt.wantType, result.Data)
				assert.Equal(t, tt.wantW, w, "encoded width")
				assert.Equal(t, tt.wantH, h, "encoded height")
			}
			if tt.opts.Format == "jpeg" {
				assert.Less(t, len(result.Data), len(source), "a smaller JPEG should be smaller than the source PNG")
			}
		})
	}
}

func TestImageTransformer_Transform_RejectsOversizedOptions(t *testing.T) {
	InitVips()

	tr := NewImageTransformer(1024, 1024)
	_, err := tr.Transform(bytes.NewReader(encodeTestPNG(t, 32, 32)), "image/png", &TransformOptions{Width: 4096})
	require.Error(t, err, "width beyond the configured maximum must be refused, not silently produced")
}
