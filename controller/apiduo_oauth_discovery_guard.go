package controller

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// fetchDiscoveryURLSafe fetches an operator-supplied OIDC discovery URL under
// strict SSRF controls and writes standardized console errors on failure.
func fetchDiscoveryURLSafe(c *gin.Context, ctx context.Context, targetURL string) (*http.Response, error) {
	resp, err := service.FetchProtectedAdminHTTPResponse(ctx, targetURL, 15*time.Second, 2<<20)
	if err == nil {
		return resp, nil
	}
	if service.IsProtectedFetchBlockedError(err) {
		code := "OIDC_DISCOVERY_URL_BLOCKED"
		msg := "This Discovery URL is not allowed for security reasons"
		c.Set("security_error_code", code)
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage(msg), gin.H{"code": code})
		return nil, err
	}
	if errors.Is(err, service.ErrProtectedFetchTooLarge) {
		code := "OIDC_DISCOVERY_RESPONSE_TOO_LARGE"
		msg := "Discovery response is too large (maximum 2 MiB)"
		c.Set("security_error_code", code)
		common.ApiErrorStatus(c, http.StatusBadGateway, common.NewMessage(msg), gin.H{"code": code})
		return nil, err
	}
	common.ApiErrorT(c, "Unable to connect to {{provider}} server, please try again later", providerParams("OIDC"))
	return nil, err
}
