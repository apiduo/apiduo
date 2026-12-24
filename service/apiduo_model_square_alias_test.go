package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
)

func TestFoldedModelAliasesAndUsageMerge(t *testing.T) {
	pricing := []model.Pricing{
		{ModelName: "main"},
		{ModelName: "alias", AliasOf: "main"},
		{ModelName: "chained", AliasOf: "alias"}, // 目标本身是别名，不折叠
		{ModelName: "orphan", AliasOf: "absent"}, // 主模型未上架，不折叠
		{ModelName: "self", AliasOf: "self"},     // 指向自身，不折叠
	}
	folded := FoldedModelAliases(pricing)
	assert.Equal(t, map[string]string{"alias": "main"}, folded)

	totals := []model.ModelUsageTotal{
		{ModelName: "main", Requests: 10, Tokens: 100},
		{ModelName: "alias", Requests: 5, Tokens: 50},
		{ModelName: "other", Requests: 1, Tokens: 1},
	}
	merged := foldAliasUsageTotals(totals, folded)
	assert.Equal(t, []model.ModelUsageTotal{
		{ModelName: "main", Requests: 15, Tokens: 150},
		{ModelName: "other", Requests: 1, Tokens: 1},
	}, merged)
}
