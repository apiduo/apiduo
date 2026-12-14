package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FindUserIDsByKeyword 的语义要与用户管理页的 SearchUsers 一致：
// username / email / display_name 子串匹配，纯数字额外按 id 精确匹配。
func TestFindUserIDsByKeyword(t *testing.T) {
	require.NoError(t, DB.Where("id IN ?", []int{9201, 9202}).Delete(&User{}).Error)
	require.NoError(t, DB.Create(&User{Id: 9201, Username: "apiduo-uk-zeta", Email: "zeta@apiduo.test", DisplayName: "Zeta Display", AffCode: "apiduo-uk-aff-1"}).Error)
	require.NoError(t, DB.Create(&User{Id: 9202, Username: "apiduo-uk-eta", Email: "eta@example.org", DisplayName: "Omega Panel", AffCode: "apiduo-uk-aff-2"}).Error)
	t.Cleanup(func() { require.NoError(t, DB.Where("id IN ?", []int{9201, 9202}).Delete(&User{}).Error) })

	ids, err := FindUserIDsByKeyword("apiduo-uk-zeta", 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{9201}, ids, "username substring")

	ids, err = FindUserIDsByKeyword("apiduo-uk-", 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{9201, 9202}, ids, "username prefix matches both")

	ids, err = FindUserIDsByKeyword("zeta@apiduo", 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{9201}, ids, "email substring")

	ids, err = FindUserIDsByKeyword("Omega Panel", 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{9202}, ids, "display name substring")

	ids, err = FindUserIDsByKeyword("9201", 0)
	require.NoError(t, err)
	assert.Contains(t, ids, 9201, "numeric keyword also matches id")

	ids, err = FindUserIDsByKeyword("no-such-user-xyz", 0)
	require.NoError(t, err)
	assert.Empty(t, ids, "a keyword that matches nobody is an empty set, not a wildcard")

	ids, err = FindUserIDsByKeyword("   ", 0)
	require.NoError(t, err)
	assert.Nil(t, ids, "blank keyword means no filter")
}
