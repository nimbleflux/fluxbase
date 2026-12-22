package ai

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression: the end-user knowledge-base routes built their handler without
// the OCR service, so image-based PDFs uploaded by users (SDK path) failed
// with "OCR is not available" even when OCR was configured and worked on the
// admin upload routes.
func TestUserKnowledgeBaseHandler_SetOCRService(t *testing.T) {
	newHandler := func(t *testing.T) *UserKnowledgeBaseHandler {
		t.Helper()
		h := NewUserKnowledgeBaseHandlerWithProcessor(nil, nil)
		require.NotNil(t, h.textExtractor)
		assert.Nil(t, h.textExtractor.ocrService, "starts text-only")
		return h
	}

	enabled := &OCRService{enabled: true}
	t.Run("enabled service is wired into the extractor", func(t *testing.T) {
		h := newHandler(t)
		h.SetOCRService(enabled)
		require.NotNil(t, h.textExtractor.ocrService)
		assert.Same(t, enabled, h.textExtractor.ocrService)
	})
	t.Run("disabled service keeps the handler text-only", func(t *testing.T) {
		h := newHandler(t)
		h.SetOCRService(&OCRService{enabled: false})
		assert.Nil(t, h.textExtractor.ocrService)
	})
	t.Run("nil service is a no-op", func(t *testing.T) {
		h := newHandler(t)
		h.SetOCRService(nil)
		assert.Nil(t, h.textExtractor.ocrService)
	})
}

// The OCR fallback must recognise every MIME type the text-only extractor
// accepts, otherwise enabling OCR would narrow what users can upload.
func TestTextExtractorWithOCR_SupportsSameMimeTypes(t *testing.T) {
	textOnly := NewTextExtractor().SupportedMimeTypes()
	withOCR := NewTextExtractorWithOCR(&OCRService{enabled: true}).SupportedMimeTypes()
	assert.Equal(t, textOnly, withOCR)
	require.Contains(t, withOCR, "application/pdf", "PDF is the type the OCR fallback applies to")
}
