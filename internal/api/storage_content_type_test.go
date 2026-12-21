package api

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nimbleflux/fluxbase/internal/storage"
)

// Regression: local storage used to report application/octet-stream for any
// object uploaded without custom metadata, so downloads had the wrong type and
// image transforms were skipped. The recorded MIME type must win for those.
func TestEffectiveObjectContentType(t *testing.T) {
	tests := []struct {
		name      string
		provider  string
		recorded  string
		expected  string
		genericIn bool
	}{
		{name: "provider knows the type", provider: "image/png", recorded: "image/jpeg", expected: "image/png"},
		{name: "provider type with parameters", provider: "image/png; charset=binary", recorded: "image/jpeg", expected: "image/png"},
		{name: "provider generic, row recorded a type", provider: "application/octet-stream", recorded: "image/webp", expected: "image/webp", genericIn: true},
		{name: "provider generic in any case", provider: "Application/Octet-Stream", recorded: "text/plain", expected: "text/plain", genericIn: true},
		{name: "provider empty, row recorded a type", provider: "", recorded: "application/pdf", expected: "application/pdf", genericIn: true},
		{name: "both generic keeps provider value", provider: "application/octet-stream", recorded: "application/octet-stream", expected: "application/octet-stream", genericIn: true},
		{name: "nothing known keeps provider value", provider: "", recorded: "", expected: "", genericIn: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.genericIn, isGenericContentType(tt.provider))
			assert.Equal(t, tt.expected, effectiveObjectContentType(tt.provider, tt.recorded))
		})
	}
}

// canTransformRequest is the single gate every download path uses before
// attempting a transform. On builds without libvips it must be false, so the
// original image is served without a failing attempt (and warning) per request.
func TestStorageHandler_CanTransformRequest(t *testing.T) {
	// NewImageTransformerWithOptions exists in both the libvips and stub builds.
	h := &StorageHandler{transformer: storage.NewImageTransformerWithOptions(storage.TransformerOptions{})}

	assert.Equal(t, storage.VipsAvailable(), h.canTransformRequest("image/png"), "image, transformer configured")
	assert.False(t, h.canTransformRequest("application/pdf"), "not an image")
	assert.False(t, h.canTransformRequest("application/octet-stream"), "generic type is not an image")

	h.transformer = nil
	assert.False(t, h.canTransformRequest("image/png"), "transforms disabled in configuration")
}
