package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMetadataMigrationRollbackRestoresAbsentContractState(t *testing.T) {
	modelContractDB(t)
	m := Model{ModelName: "rollback-absent-model", Status: 1, NameRule: NameRuleExact, Kind: "model", Endpoints: `["image-generation"]`}
	require.NoError(t, DB.Create(&m).Error)

	beforeRow, err := GetModelContract(m.Id)
	require.NoError(t, err)
	require.Nil(t, beforeRow, "precondition: no explicit contract")

	applied, conflicts, validation, rbItems, err := ApplyMetadataMigration([]MetadataMigrationApplyItem{
		{ModelID: m.Id, Template: "images.generate@1", Delta: map[string]any{}, ExpectedRevision: 0},
	})
	require.NoError(t, err)
	require.Empty(t, conflicts)
	require.Empty(t, validation)
	require.Len(t, applied, 1)
	require.Len(t, rbItems, 1)
	require.True(t, rbItems[0].RestoreAbsent, "rollback item must mark RestoreAbsent for model that had no contract")

	// Execute rollback via rollback_items.
	rbApplied, rbConflicts, rbValidation, _, rbErr := ApplyMetadataMigration(rbItems)
	require.NoError(t, rbErr)
	require.Empty(t, rbConflicts)
	require.Empty(t, rbValidation)
	require.Len(t, rbApplied, 1)

	afterRow, err := GetModelContract(m.Id)
	require.NoError(t, err)
	require.Nil(t, afterRow, "rollback must restore absent state (no explicit contract row), never leave delta={} pinned as source=contract")

	v, err := ResolveModelContract(m.Id)
	require.NoError(t, err)
	for _, op := range v.Operations {
		if op.Operation == "images.generate" {
			assert.Equal(t, "template", op.Source, "source must revert to pre-migration template derivation")
		}
	}
}
