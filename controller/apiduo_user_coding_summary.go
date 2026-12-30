package controller

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type adminUserCodingListItem struct {
	*model.User
	GrowthQuota30d int                      `json:"growth_quota_30d"`
	GrowthTrend    string                   `json:"growth_trend"`
	GrowthTier     string                   `json:"growth_tier"`
	Coding         *model.UserCodingSummary `json:"coding"`
}

// AdminListUsersWithCoding 返回与 /api/user/ 分页、筛选、排序参数兼容的用户列表，
// 并为每行附带 Token Plan（Coding）摘要、增长列，且 Search 路径同样保留增长数据。
func AdminListUsersWithCoding(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	pageSize := pageInfo.GetPageSize()
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	page := pageInfo.GetPage()
	if page <= 0 {
		page = 1
	}

	codingFilter := c.Query("coding_status")
	planID, _ := strconv.Atoi(c.Query("plan_id"))

	baseQuery := applyDomainListBaseFilters(c, model.DB.Model(&model.User{}).Unscoped())
	if statusStr := c.Query("status"); statusStr != "" {
		if status, err := strconv.Atoi(statusStr); err == nil {
			if status == -1 {
				baseQuery = baseQuery.Where("deleted_at IS NOT NULL")
			} else {
				baseQuery = baseQuery.Where("deleted_at IS NULL").Where("status = ?", status)
			}
		}
	} else {
		// 未显式筛选状态时默认排除已软删用户，与「全部用户」日常运营口径一致（已删可通过 status=-1 查）。
		baseQuery = baseQuery.Where("deleted_at IS NULL")
	}

	var err error
	baseQuery, err = model.ApplyUserCodingFilter(baseQuery, codingFilter, planID, 0.8)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	var total int64
	if err := baseQuery.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}

	sortOpt := model.NewUserSortOptions(c.Query("sort_by"), c.Query("sort_order"))
	users := make([]*model.User, 0)
	if err := sortOpt.Apply(baseQuery.Session(&gorm.Session{})).Omit("password", "access_token").
		Limit(pageSize).Offset((page - 1) * pageSize).Find(&users).Error; err != nil {
		common.ApiError(c, err)
		return
	}

	ids := make([]int, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.Id)
	}
	codingSummaries := model.ListUserCodingSummaries(c.Request.Context(), ids)
	boards, err := model.GetGrowthBoardsByUserIds(ids)
	if err != nil {
		boards = map[int]model.GrowthUserBoard{}
	}

	items := make([]adminUserCodingListItem, 0, len(users))
	for _, u := range users {
		row := adminUserCodingListItem{User: u, Coding: codingSummaries[u.Id]}
		if b, ok := boards[u.Id]; ok {
			row.GrowthQuota30d = b.Quota30d
			row.GrowthTrend = b.Trend
			row.GrowthTier = b.EffectiveTier()
		}
		items = append(items, row)
	}

	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func AdminGetUserCodingDetail(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	if !checkDomainTargetUserPermission(c, id, false) {
		return
	}
	detail, err := model.GetUserCodingDetail(c.Request.Context(), id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, detail)
}
