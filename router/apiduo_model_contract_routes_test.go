package router

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModelContractRoutesSkipMigrationOnNonMaster(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	wasMaster, previousDB := common.IsMasterNode, model.DB
	t.Cleanup(func() {
		common.IsMasterNode, model.DB = wasMaster, previousDB
		require.NoError(t, pool.Close())
	})
	common.IsMasterNode, model.DB = false, db
	r := gin.New()
	registerApiduoModelContract(r.Group("/api"))
	assert.False(t, db.Migrator().HasTable(&model.ModelContract{}))
	var routes []string
	for _, route := range r.Routes() {
		routes = append(routes, route.Method+" "+route.Path)
	}
	assert.ElementsMatch(t, []string{
		"GET /api/apiduo/model-contracts/templates",
		"GET /api/apiduo/model-contracts",
		"POST /api/apiduo/model-contracts/preview",
		"PUT /api/apiduo/model-contracts/:modelId",
		"DELETE /api/apiduo/model-contracts/:modelId",
		"POST /api/apiduo/model-contracts/migrate-preview",
		"POST /api/apiduo/model-contracts/migrate-apply",
	}, routes)
}
