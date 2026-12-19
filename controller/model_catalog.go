package controller

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"

	"github.com/gin-gonic/gin"
)

// GetModelCatalog serves the public model catalog.
//
// This used to answer with "channel type -> the model names that adaptor
// advertises", which is a channel configuration reference: 599 upstream names,
// only 8 of them sellable here. The catalog answers the caller's question
// instead — what can I call, on which endpoint, in which group.
func GetModelCatalog(c *gin.Context) {
	catalog, err := model.GetModelCatalog()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// 场景片随目录一起下发：它们是对这份数据的判读，分成两个请求只会让
	// 首屏先画出一排错数字再跳一次。空配置时字段省略，前端只用内置场景。
	scenes, sceneOrder := model.CurrentPlazaSceneSetting()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    catalog,
		// Keep release_days aligned with the server calendar even for cached catalogs.
		"today": time.Now().Format(time.DateOnly),
		// scene_order 是显式的展示顺序（含内置场景）；没配过就是空，前端用默认次序。
		"scenes":       scenes,
		"scene_order":  sceneOrder,
		"plaza_banner": console_setting.GetPlazaBanner(),
	})
}

// BackfillModelMeta creates the metadata rows that the console edits.
//
// Models served by a channel but missing from the models table cannot be given
// a description: the console lists the table, not the abilities. Running this
// once turns the 64 sellable models into 64 empty rows to fill in.
func BackfillModelMeta(c *gin.Context) {
	names, err := model.ListSellableModelNames()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	result, err := model.BackfillModelMeta(names)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
