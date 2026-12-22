package ai

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// error_message is nullable, and a successfully indexed document carries NULL
// there. The document scans read it into a non-nullable string, so without
// COALESCE every successful document 500ed the detail endpoint and was
// silently dropped from the list and the recovery sweep.
func TestKnowledgeBaseStorage_DocumentWithNullErrorMessage(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	if aiTestDB == nil {
		t.Skip("no shared test database")
	}
	ctx := context.Background()
	storage := NewKnowledgeBaseStorage(aiTestDB)

	kbID, docID := uuid.New(), uuid.New()
	cleanup := func() {
		_, _ = aiTestDB.Exec(ctx, `DELETE FROM ai.knowledge_bases WHERE id = $1::uuid`, kbID)
	}
	cleanup()
	t.Cleanup(cleanup)

	// The KB row is required by the documents foreign key; its own columns have
	// defaults or are nullable. The upload path fills title, source_url,
	// mime_type and content_hash; error_message stays NULL for a successfully
	// indexed document — that NULL is what the scans could not read.
	_, err := aiTestDB.Exec(ctx, `
		INSERT INTO ai.knowledge_bases (id, name, namespace)
		VALUES ($1::uuid, 'null-errmsg-test', 'default')`, kbID)
	require.NoError(t, err)
	_, err = aiTestDB.Exec(ctx, `
		INSERT INTO ai.documents (id, knowledge_base_id, title, source_url, source_type, mime_type,
			content, content_hash, status, chunks_count)
		VALUES ($1::uuid, $2::uuid, 'null-errmsg', 'storage://kb/scan.pdf', 'manual', 'application/pdf',
			'hello', 'hash-null-errmsg', 'indexed', 1)`,
		docID, kbID)
	require.NoError(t, err)

	t.Run("GetDocument reads a successful document", func(t *testing.T) {
		doc, err := storage.GetDocument(ctx, docID.String())

		require.NoError(t, err)
		require.NotNil(t, doc)
		assert.Equal(t, docID.String(), doc.ID)
		assert.Equal(t, "", doc.ErrorMessage)
	})

	t.Run("ListDocuments does not drop it", func(t *testing.T) {
		docs, err := storage.ListDocuments(ctx, kbID.String())

		require.NoError(t, err)
		require.Len(t, docs, 1)
		assert.Equal(t, docID.String(), docs[0].ID)
	})

	t.Run("GetPendingDocuments does not drop it", func(t *testing.T) {
		docs, err := storage.GetPendingDocuments(ctx, 10)

		require.NoError(t, err)
		for _, doc := range docs {
			assert.NotEqual(t, docID.String(), doc.ID, "an indexed document is not pending")
		}
	})
}
