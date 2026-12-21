//go:build vips
// +build vips

package storage

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/davidbyttow/govips/v2/vips"
)

// These types, errors, and constants are defined in transform_types.go to be shared between vips and non-vips builds

// NewImageTransformer creates a new image transformer
// Note: vips.Startup() should be called once at application startup
func NewImageTransformer(maxWidth, maxHeight int) *ImageTransformer {
	return NewImageTransformerWithOptions(TransformerOptions{
		MaxWidth:  maxWidth,
		MaxHeight: maxHeight,
	})
}

// NewImageTransformerWithOptions creates a new image transformer with full options
func NewImageTransformerWithOptions(opts TransformerOptions) *ImageTransformer {
	if opts.MaxWidth <= 0 {
		opts.MaxWidth = MaxTransformDimension
	}
	if opts.MaxHeight <= 0 {
		opts.MaxHeight = MaxTransformDimension
	}
	if opts.MaxTotalPixels <= 0 {
		opts.MaxTotalPixels = DefaultMaxTotalPixels
	}
	if opts.BucketSize <= 0 {
		opts.BucketSize = DefaultBucketSize
	}

	return &ImageTransformer{
		initialized:    true,
		maxWidth:       opts.MaxWidth,
		maxHeight:      opts.MaxHeight,
		maxTotalPixels: opts.MaxTotalPixels,
		bucketSize:     opts.BucketSize,
		maxSourceBytes: opts.MaxSourceBytes,
	}
}

// InitVips initializes the vips library. Call this once at application startup.
func InitVips() {
	vips.Startup(nil)
}

// ShutdownVips shuts down the vips library. Call this at application shutdown.
func ShutdownVips() {
	vips.Shutdown()
}

// VipsAvailable reports whether this build can transform images (libvips is
// compiled in). Builds without it must not advertise image transformations.
func VipsAvailable() bool {
	return true
}

// ValidateOptions validates and normalizes transform options
func (t *ImageTransformer) ValidateOptions(opts *TransformOptions) error {
	if opts == nil {
		return nil
	}

	// Validate dimensions
	if opts.Width < 0 || opts.Height < 0 {
		return fmt.Errorf("%w: dimensions cannot be negative", ErrInvalidDimensions)
	}

	// Apply dimension bucketing to reduce cache key variations
	if opts.Width > 0 {
		opts.Width = BucketDimension(opts.Width, t.bucketSize)
	}
	if opts.Height > 0 {
		opts.Height = BucketDimension(opts.Height, t.bucketSize)
	}

	if opts.Width > t.maxWidth {
		return fmt.Errorf("%w: width exceeds maximum of %d", ErrImageTooLarge, t.maxWidth)
	}

	if opts.Height > t.maxHeight {
		return fmt.Errorf("%w: height exceeds maximum of %d", ErrImageTooLarge, t.maxHeight)
	}

	// Check total pixel count to prevent memory exhaustion
	if opts.Width > 0 && opts.Height > 0 {
		totalPixels := opts.Width * opts.Height
		if totalPixels > t.maxTotalPixels {
			return fmt.Errorf("%w: %d pixels exceeds maximum of %d", ErrTooManyPixels, totalPixels, t.maxTotalPixels)
		}
	} else if err := t.checkOneDimensionPixels(opts); err != nil {
		// Single-axis request: bound the derived dimension's worst case.
		return err
	}

	// Validate format
	if opts.Format != "" {
		format := strings.ToLower(opts.Format)
		if !SupportedOutputFormats[format] {
			return fmt.Errorf("%w: %s", ErrUnsupportedFormat, opts.Format)
		}
		opts.Format = format
	}

	// Normalize quality
	if opts.Quality <= 0 {
		opts.Quality = 80
	} else if opts.Quality > 100 {
		opts.Quality = 100
	}

	// Normalize fit mode
	if opts.Fit == "" {
		opts.Fit = FitCover
	}

	return nil
}

// Transform transforms an image according to the provided options
func (t *ImageTransformer) Transform(data io.Reader, contentType string, opts *TransformOptions) (*TransformResult, error) {
	if !t.initialized {
		return nil, ErrVipsNotInitialized
	}

	if opts == nil {
		return nil, nil
	}

	// Validate options
	if err := t.ValidateOptions(opts); err != nil {
		return nil, err
	}

	// Check if transformation is needed
	if opts.Width == 0 && opts.Height == 0 && opts.Format == "" {
		return nil, nil // No transformation needed
	}

	// Check if content type is supported
	if !CanTransform(contentType) {
		return nil, fmt.Errorf("%w: %s", ErrNotAnImage, contentType)
	}

	// Read the source into memory, bounded by the source byte cap. The cap
	// bounds decoder input independently of any header values (defense in
	// depth against decompression bombs with lying/truncated headers).
	limit := t.sourceByteLimit()
	imageData, err := io.ReadAll(io.LimitReader(data, limit+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read image data: %w", err)
	}
	if int64(len(imageData)) > limit {
		return nil, fmt.Errorf("%w: source exceeds the maximum of %d bytes", ErrImageTooLarge, limit)
	}

	// Load the image. libvips loads lazily: this only decodes the header —
	// pixel data is not decoded until a pixel operation runs below, so the
	// declared-dimension check that follows is cheap and happens BEFORE any
	// full decode.
	image, err := vips.NewImageFromBuffer(imageData)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTransformFailed, err)
	}
	defer image.Close()

	// Reject sources whose declared dimensions exceed the pixel cap before
	// any pixel operation (e.g. 100000x100000 PNGs or oversized SVG canvases).
	// Note: SVG (image/svg+xml) is a documented transform input; its raster
	// output stays bounded because every target dimension below is clamped to
	// maxWidth/maxHeight and checked against maxTotalPixels.
	if int64(image.Width())*int64(image.Height()) > int64(t.maxTotalPixels) {
		return nil, fmt.Errorf("%w: source is %dx%d = %d pixels, maximum is %d",
			ErrTooManyPixels, image.Width(), image.Height(), int64(image.Width())*int64(image.Height()), t.maxTotalPixels)
	}

	// Get original dimensions
	origWidth := image.Width()
	origHeight := image.Height()

	// Calculate target dimensions
	targetWidth, targetHeight := t.calculateDimensions(origWidth, origHeight, opts.Width, opts.Height, opts.Fit)

	// Exact total-pixel check on the computed target (catches single-axis
	// upscale requests whose derived dimension pushes past the cap).
	if int64(targetWidth)*int64(targetHeight) > int64(t.maxTotalPixels) {
		return nil, fmt.Errorf("%w: target %dx%d = %d pixels exceeds maximum of %d",
			ErrTooManyPixels, targetWidth, targetHeight, int64(targetWidth)*int64(targetHeight), t.maxTotalPixels)
	}

	// Resize if needed
	if targetWidth != origWidth || targetHeight != origHeight {
		// Calculate scale factors
		hScale := float64(targetWidth) / float64(origWidth)
		vScale := float64(targetHeight) / float64(origHeight)

		// For cover mode, we may need to crop after resize
		if opts.Fit == FitCover && (opts.Width > 0 && opts.Height > 0) {
			// Scale to cover the target dimensions
			scale := max(hScale, vScale)
			if err := image.Resize(scale, vips.KernelLanczos3); err != nil {
				return nil, fmt.Errorf("%w: resize failed: %v", ErrTransformFailed, err)
			}

			// Crop to exact dimensions if needed
			if image.Width() > targetWidth || image.Height() > targetHeight {
				left := (image.Width() - targetWidth) / 2
				top := (image.Height() - targetHeight) / 2
				if err := image.ExtractArea(left, top, targetWidth, targetHeight); err != nil {
					return nil, fmt.Errorf("%w: crop failed: %v", ErrTransformFailed, err)
				}
			}
		} else if opts.Fit == FitFill {
			// Stretch to exactly the target: each axis is scaled independently
			// (Resize alone keeps the aspect ratio, which left the height wrong).
			if err := image.ResizeWithVScale(hScale, vScale, vips.KernelLanczos3); err != nil {
				return nil, fmt.Errorf("%w: resize failed: %v", ErrTransformFailed, err)
			}
		} else {
			// For contain, inside, outside - uniform scaling
			scale := min(hScale, vScale)
			if opts.Fit == FitOutside {
				scale = max(hScale, vScale)
			}
			if opts.Fit == FitInside && scale > 1 {
				scale = 1 // Only scale down
			}
			if err := image.Resize(scale, vips.KernelLanczos3); err != nil {
				return nil, fmt.Errorf("%w: resize failed: %v", ErrTransformFailed, err)
			}
		}
	}

	// Determine output format
	outputFormat := t.determineOutputFormat(contentType, opts.Format)

	// Export to the target format
	var outputData []byte
	var outputContentType string

	exportParams := t.getExportParams(outputFormat, opts.Quality)

	switch outputFormat {
	case "webp":
		outputData, _, err = image.ExportWebp(exportParams.(*vips.WebpExportParams))
		outputContentType = "image/webp"
	case "jpg", "jpeg":
		outputData, _, err = image.ExportJpeg(exportParams.(*vips.JpegExportParams))
		outputContentType = "image/jpeg"
	case "png":
		outputData, _, err = image.ExportPng(exportParams.(*vips.PngExportParams))
		outputContentType = "image/png"
	case "avif":
		outputData, _, err = image.ExportAvif(exportParams.(*vips.AvifExportParams))
		outputContentType = "image/avif"
	default:
		// Fall back to original format or JPEG
		outputData, _, err = image.ExportJpeg(&vips.JpegExportParams{Quality: opts.Quality})
		outputContentType = "image/jpeg"
	}

	if err != nil {
		return nil, fmt.Errorf("%w: export failed: %v", ErrTransformFailed, err)
	}

	return &TransformResult{
		Data:        outputData,
		ContentType: outputContentType,
		Width:       image.Width(),
		Height:      image.Height(),
	}, nil
}

// TransformReader transforms an image and returns a reader for the result
func (t *ImageTransformer) TransformReader(data io.Reader, contentType string, opts *TransformOptions) (io.ReadCloser, string, int64, error) {
	result, err := t.Transform(data, contentType, opts)
	if err != nil {
		return nil, "", 0, err
	}

	if result == nil {
		return nil, "", 0, nil
	}

	return io.NopCloser(bytes.NewReader(result.Data)), result.ContentType, int64(len(result.Data)), nil
}

// calculateDimensions calculates the target dimensions based on fit mode
func (t *ImageTransformer) calculateDimensions(origWidth, origHeight, targetWidth, targetHeight int, fit FitMode) (int, int) {
	var calcWidth, calcHeight int

	// If both dimensions are specified, use them
	if targetWidth > 0 && targetHeight > 0 {
		calcWidth, calcHeight = targetWidth, targetHeight
	} else if targetWidth > 0 && targetHeight == 0 {
		// If only width is specified, calculate height to maintain aspect ratio
		ratio := float64(origHeight) / float64(origWidth)
		calcWidth = targetWidth
		calcHeight = int(float64(targetWidth) * ratio)
	} else if targetHeight > 0 && targetWidth == 0 {
		// If only height is specified, calculate width to maintain aspect ratio
		ratio := float64(origWidth) / float64(origHeight)
		calcWidth = int(float64(targetHeight) * ratio)
		calcHeight = targetHeight
	} else {
		// No resize needed
		return origWidth, origHeight
	}

	// Clamp calculated dimensions to max limits to prevent overflow
	if calcWidth > t.maxWidth {
		calcWidth = t.maxWidth
	}
	if calcHeight > t.maxHeight {
		calcHeight = t.maxHeight
	}

	return calcWidth, calcHeight
}

// determineOutputFormat determines the output format based on input and options
func (t *ImageTransformer) determineOutputFormat(inputContentType, requestedFormat string) string {
	if requestedFormat != "" {
		return requestedFormat
	}

	// Default to input format if supported as output
	switch inputContentType {
	case "image/jpeg":
		return "jpg"
	case "image/png":
		return "png"
	case "image/webp":
		return "webp"
	case "image/avif":
		return "avif"
	default:
		// Default to JPEG for unsupported formats (like GIF, BMP, TIFF)
		return "jpg"
	}
}

// getExportParams returns the appropriate export parameters for the format
func (t *ImageTransformer) getExportParams(format string, quality int) interface{} {
	switch format {
	case "webp":
		return &vips.WebpExportParams{
			Quality:  quality,
			Lossless: false,
		}
	case "jpg", "jpeg":
		return &vips.JpegExportParams{
			Quality:        quality,
			OptimizeCoding: true,
		}
	case "png":
		// PNG doesn't have quality per se, but we can control compression
		compression := 6 // Default compression level
		if quality > 80 {
			compression = 9 // Maximum compression for high quality setting
		} else if quality < 50 {
			compression = 3 // Less compression for speed
		}
		return &vips.PngExportParams{
			Compression: compression,
		}
	case "avif":
		return &vips.AvifExportParams{
			Quality:  quality,
			Lossless: false,
			Speed:    5, // Balance between speed and quality
		}
	default:
		return &vips.JpegExportParams{Quality: quality}
	}
}
