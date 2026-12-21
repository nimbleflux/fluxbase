package ai

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression: the per-KB quota columns were never selected, so every loaded
// knowledge base reported a limit of 0 and CheckKBQuota rejected every
// document added to it ("Knowledge base quota exceeded", limit 0).
// Every loader must populate the limits from the stored row.
func TestKnowledgeBaseStorage_LoadsQuotaLimits(t *testing.T) {
	requireDB(t)
	ctx := aiTestCtx(t)
	store := NewKnowledgeBaseStorage(aiTestDB)
	created := createTestKB(t, ctx, store)
	expected := DefaultKBQuotaLimits()

	assertLoaded := func(t *testing.T, kb *KnowledgeBase) {
		t.Helper()
		require.NotNil(t, kb)
		assert.Equal(t, expected.MaxDocuments, kb.QuotaMaxDocuments)
		assert.Equal(t, expected.MaxChunks, kb.QuotaMaxChunks)
		assert.Equal(t, expected.MaxStorageBytes, kb.QuotaMaxStorageBytes)
	}

	byID, err := store.GetKnowledgeBase(ctx, created.ID)
	require.NoError(t, err)
	t.Run("by id", func(t *testing.T) { assertLoaded(t, byID) })

	byName, err := store.GetKnowledgeBaseByName(ctx, created.Name, created.Namespace)
	require.NoError(t, err)
	t.Run("by name", func(t *testing.T) { assertLoaded(t, byName) })

	listed, err := store.ListKnowledgeBases(ctx, created.Namespace, false)
	require.NoError(t, err)
	var fromList *KnowledgeBase
	for i := range listed {
		if listed[i].ID == created.ID {
			fromList = &listed[i]
		}
	}
	t.Run("from list", func(t *testing.T) { assertLoaded(t, fromList) })
}

// A freshly created knowledge base must accept documents, and still enforce
// its limit once it is reached.
func TestQuotaService_CheckKBQuota_FreshKnowledgeBaseAllowsDocuments(t *testing.T) {
	requireDB(t)
	ctx := aiTestCtx(t)
	store := NewKnowledgeBaseStorage(aiTestDB)
	created := createTestKB(t, ctx, store)
	svc := NewQuotaService(store)

	require.NoError(t, svc.CheckKBQuota(ctx, created.ID, 1, 0, 1024), "first document must be accepted")

	over := DefaultKBQuotaLimits().MaxDocuments + 1
	err := svc.CheckKBQuota(ctx, created.ID, over, 0, 0)
	require.Error(t, err, "exceeding the stored limit must be rejected")
	assert.True(t, IsQuotaError(err))
	assert.Contains(t, err.Error(), "documents")
}
