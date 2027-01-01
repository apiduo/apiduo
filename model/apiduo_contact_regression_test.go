// APIDUO:contact-support: regression tests for draft optimistic lock & release detail.
package model

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/setting/contact_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMutateContactDraftRejectsEmptyOrInvalidBaselineOnExistingDraft(t *testing.T) {
	setupContactModelTestDB(t)

	// Initial write on empty store with empty baseline is allowed (first-write bootstrap).
	tree1 := contact_setting.DefaultTree()
	tree1.Global.Fields["title"] = "Baseline Draft Title"
	_, err := MutateContactDraft("", func(cur contact_setting.Tree) (contact_setting.Tree, error) {
		return tree1, nil
	})
	require.NoError(t, err)

	// Attack 1: non-empty draft exists, attacker supplies empty base_draft_json -> must return DRAFT_CONFLICT.
	overwrite := tree1
	overwrite.Global.Fields["title"] = "Hacked By Empty Baseline"
	_, err = MutateContactDraft("", func(cur contact_setting.Tree) (contact_setting.Tree, error) {
		return overwrite, nil
	})
	var dc *ContactDraftConflictError
	require.ErrorAs(t, err, &dc)
	assert.Equal(t, "Baseline Draft Title", GetDraftContactTree().Global.Fields["title"])

	// Attack 2: invalid JSON baseline -> must return DRAFT_CONFLICT (not silently ignore parse error).
	_, err = MutateContactDraft("{not-valid-json", func(cur contact_setting.Tree) (contact_setting.Tree, error) {
		return overwrite, nil
	})
	require.ErrorAs(t, err, &dc)
	assert.Equal(t, "Baseline Draft Title", GetDraftContactTree().Global.Fields["title"])

	// Legitimate update with exact base JSON returned from GetDraftContactTree still succeeds.
	rawBase, _ := json.Marshal(GetDraftContactTree())
	_, err = MutateContactDraft(string(rawBase), func(cur contact_setting.Tree) (contact_setting.Tree, error) {
		return overwrite, nil
	})
	require.NoError(t, err)
	assert.Equal(t, "Hacked By Empty Baseline", GetDraftContactTree().Global.Fields["title"])
}

func TestReleaseDetailIncludesTreeJSONWhileListOmitsIt(t *testing.T) {
	setupContactModelTestDB(t)
	tree := contact_setting.DefaultTree()
	tree.Global.Fields["enabled"] = true
	env, err := PublishContactDraft(0, "snapshot content check", "root", &tree)
	require.NoError(t, err)

	detail, err := GetContactRelease(env.Revision)
	require.NoError(t, err)
	bDetail, _ := json.Marshal(detail)
	var mDetail map[string]any
	require.NoError(t, json.Unmarshal(bDetail, &mDetail))
	tj, ok := mDetail["tree_json"].(string)
	require.True(t, ok, "single release response must include tree_json")
	assert.Contains(t, tj, "global")

	list, _, err := ListContactReleases(1, 10)
	require.NoError(t, err)
	require.NotEmpty(t, list)
	bList, _ := json.Marshal(list)
	assert.NotContains(t, string(bList), "tree_json", "list response must stay metadata-only")
}
