package controller

import (
	"errors"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// GetPublicModelCatalog serves GET /api/apiduo/model-catalog.
//
// Visibility matches /api/pricing:
//   - Route-level HeaderNavModuleAuth("pricing") governs plaza visibility;
//   - Only plaza-visible models (not pending/retired hidden from plaza) are returned;
//   - Supports optional Bearer sk-... API token (or browser session) to scope
//     results to the caller's usable groups. Invalid bearer tokens get 401.
func GetPublicModelCatalog(c *gin.Context) {
	c.Header("Cache-Control", "private, max-age=0, must-revalidate")

	usableGroup, userGroup, viewerKey, isAuthedViewer, err := resolveCatalogViewer(c)
	if err != nil {
		if errors.Is(err, model.ErrDatabase) {
			common.ApiErrorStatus(c, http.StatusInternalServerError, err, gin.H{"code": "INTERNAL_ERROR"})
			return
		}
		common.ApiErrorStatus(c, http.StatusUnauthorized, errors.New("Invalid API token or group"), gin.H{"code": "TOKEN_INVALID"})
		return
	}

	items := model.BuildUnifiedModelCatalog(usableGroup)
	name := strings.TrimSpace(c.Query("name"))
	fields := strings.TrimSpace(c.Query("fields"))
	if name != "" {
		filtered := make([]model.UnifiedCatalogItem, 0, 1)
		for _, it := range items {
			if it.ModelName == name {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	if items == nil {
		items = []model.UnifiedCatalogItem{}
	}

	var payloadItems any = items
	if fields == "summary" {
		payloadItems = model.ToSummaryItems(items)
		if summaryList, ok := payloadItems.([]model.UnifiedCatalogSummaryItem); ok && summaryList == nil {
			payloadItems = []model.UnifiedCatalogSummaryItem{}
		}
	}
	revision := model.CatalogRevision(payloadItems, viewerKey)
	etag := `"` + revision + `"`
	c.Header("Vary", "Authorization, Cookie")

	if ifNoneMatchMatches(c.GetHeader("If-None-Match"), etag) {
		c.Header("ETag", etag)
		c.Status(http.StatusNotModified)
		return
	}

	c.Header("ETag", etag)
	resp := gin.H{
		"success":          true,
		"schema_version":   model.UnifiedCatalogSchemaVersion,
		"catalog_revision": revision,
		"fetched_at":       time.Now().Unix(),
		"items":            payloadItems,
	}
	if isAuthedViewer || viewerKey != "" {
		groups := make([]string, 0, len(usableGroup))
		for g := range usableGroup {
			groups = append(groups, g)
		}
		slices.Sort(groups)
		resp["viewer"] = gin.H{"groups": groups, "group": userGroup}
	}
	c.JSON(http.StatusOK, resp)
}

func resolveCatalogViewer(c *gin.Context) (usableGroup map[string]string, userGroup, viewerKey string, authed bool, err error) {
	auth := strings.TrimSpace(c.GetHeader("Authorization"))
	lowerAuth := strings.ToLower(auth)
	if strings.HasPrefix(lowerAuth, "bearer ") {
		rawToken := strings.TrimSpace(auth[7:])
		if strings.HasPrefix(rawToken, "sk-") {
			// API key (sk-...): mirror middleware.TokenAuth semantics exactly.
			rawKey := strings.TrimPrefix(rawToken, "sk-")
			token, terr := model.ValidateUserToken(rawKey)
			if terr != nil || token == nil {
				if errors.Is(terr, model.ErrDatabase) {
					return nil, "", "", false, terr
				}
				return nil, "", "", false, errors.New("invalid token")
			}
			// Token IP allowlist (mirrors TokenAuth).
			if allowIps := token.GetIpLimits(); len(allowIps) > 0 {
				ip := net.ParseIP(c.ClientIP())
				if ip == nil || !common.IsIpInCIDRList(ip, allowIps) {
					return nil, "", "", false, errors.New("token IP not allowed")
				}
			}
			uc, uerr := model.GetUserCache(token.UserId)
			if uerr != nil || uc == nil || uc.Status != common.UserStatusEnabled {
				return nil, "", "", false, errors.New("user disabled")
			}
			userGroup = uc.Group
			allUsable := service.GetUserUsableGroups(userGroup)
			if token.Group != "" {
				if _, ok := allUsable[token.Group]; !ok {
					return nil, "", "", false, errors.New("token group forbidden")
				}
				switch token.Group {
				case "auto":
					// token.Group == "auto": only groups reachable via auto-group routing are usable.
					// Never widen back to all user-usable groups when auto list is empty.
					var autoList []string
					if token.AutoGroups != "" {
						if parsed, perr := token.GetAutoGroups(); perr == nil && len(parsed) > 0 {
							autoList = service.FilterUserTokenAutoGroups(userGroup, parsed)
						} else {
							autoList = service.GetUserAutoGroup(userGroup)
						}
					} else {
						autoList = service.GetUserAutoGroup(userGroup)
					}
					kept := make(map[string]string, len(autoList))
					for _, g := range autoList {
						if _, ok := allUsable[g]; ok {
							kept[g] = allUsable[g]
						}
					}
					usableGroup = kept
				default:
					if !ratio_setting.ContainsGroupRatio(token.Group) {
						// Deprecated token group is rejected by TokenAuth.
						return nil, "", "", false, errors.New("token group deprecated")
					}
					usableGroup = map[string]string{token.Group: token.Group}
				}
			} else {
				usableGroup = allUsable
			}
			groups := make([]string, 0, len(usableGroup))
			for g := range usableGroup {
				groups = append(groups, g)
			}
			slices.Sort(groups)
			viewerKey = "sk:" + userGroup + ":" + token.Group + ":" + strings.Join(groups, ",")
			return usableGroup, userGroup, viewerKey, true, nil
		}
	}

	// Browser session or PAT already resolved by HeaderNavModuleAuth (TryUserAuth / UserAuth).
	uid := c.GetInt("id")
	if uid > 0 {
		if userCache, uerr := model.GetUserCache(uid); uerr == nil && userCache != nil {
			if userCache.Status != common.UserStatusEnabled {
				return nil, "", "", false, errors.New("user disabled")
			}
			userGroup = userCache.Group
			authed = true
		}
	}
	if userGroup == "" {
		userGroup = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	usableGroup = service.GetUserUsableGroups(userGroup)
	if !authed {
		// Anonymous visitor: same default-group scope as /api/pricing, viewer omitted.
		viewerKey = ""
	} else {
		groups := make([]string, 0, len(usableGroup))
		for g := range usableGroup {
			groups = append(groups, g)
		}
		slices.Sort(groups)
		viewerKey = "session:" + userGroup + ":" + strings.Join(groups, ",")
	}
	return usableGroup, userGroup, viewerKey, authed, nil
}

func ifNoneMatchMatches(header, etag string) bool {
	for part := range strings.SplitSeq(header, ",") {
		v := strings.TrimSpace(part)
		if v == "*" || v == etag || strings.TrimPrefix(v, "W/") == etag {
			return true
		}
	}
	return false
}
