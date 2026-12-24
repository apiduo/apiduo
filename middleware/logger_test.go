package middleware

import (
	"bytes"
	// APIDUO:single-line-log:BEGIN
	"context"
	"os/exec"
	"time"
	// APIDUO:single-line-log:END
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetUpLoggerMasksQueryCredentials(t *testing.T) {
	previousMode, previousWriter := gin.Mode(), gin.DefaultWriter
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		gin.SetMode(previousMode)
		gin.DefaultWriter = previousWriter
	})

	for _, tc := range []struct{ target, loggedPath string }{
		{"/v1/models?%6bey=first&key=second&API-Key=third&session_token=fourth&alt=sse",
			"/v1/models?API-Key=%2A%2A%2Amasked%2A%2A%2A&alt=sse&key=%2A%2A%2Amasked%2A%2A%2A&session_token=%2A%2A%2Amasked%2A%2A%2A"},
		{"/v1/models%23test%25?key=#secret&alt=#sse",
			"/v1/models%23test%25?alt=%23sse&key=%2A%2A%2Amasked%2A%2A%2A"},
		{"//v1%2Fmodels?key=secret", "//v1%2Fmodels?key=%2A%2A%2Amasked%2A%2A%2A"},
		{"/v1/models?key=bad%ZZ&%ZZ=bad&token=bad;other=true&alt=sse", "/v1/models?alt=sse"},
		{"/v1/models?key=bad%ZZ", "/v1/models?"},
		{"/v1/models?alt=sse&api-version=2024-02-01", "/v1/models?alt=sse&api-version=2024-02-01"},
		{"/api/verification?turnstile=private-code", "/api/verification?turnstile=%2A%2A%2Amasked%2A%2A%2A"},
		{"/v1/models", "/v1/models"},
		{"/%61pi/oauth/test?code=secret&state=secret", "/api/oauth/test"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			var output bytes.Buffer
			gin.DefaultWriter = &output
			router := gin.New()
			SetUpLogger(router)
			request := httptest.NewRequest(http.MethodGet, tc.target, nil)
			originalURL := *request.URL
			router.NoRoute(func(c *gin.Context) {
				assert.Equal(t, originalURL, *c.Request.URL)
				assert.Equal(t, tc.target, c.Request.RequestURI)
				c.Status(http.StatusUnauthorized)
			})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)

			require.Equal(t, http.StatusUnauthorized, response.Code)
			_, loggedPath, found := strings.Cut(strings.TrimSuffix(output.String(), "\n"), "GET ")
			require.True(t, found)
			assert.Equal(t, tc.loggedPath, loggedPath)
			assert.Equal(t, originalURL, *request.URL)
			assert.Equal(t, tc.target, request.RequestURI)
		})
	}
}

func TestAccessAndPanicLogsFollowLogRotation(t *testing.T) {
	previousMode, previousWriter, previousErrorWriter := gin.Mode(), gin.DefaultWriter, gin.DefaultErrorWriter
	previousLogDir := *common.LogDir
	gin.SetMode(gin.TestMode)
	*common.LogDir = t.TempDir()
	t.Cleanup(func() {
		gin.SetMode(previousMode)
		gin.DefaultWriter, gin.DefaultErrorWriter = previousWriter, previousErrorWriter
		*common.LogDir = previousLogDir
	})

	logger.SetupLogger()
	router := gin.New()
	router.Use(PanicRecover())
	SetUpLogger(router)
	router.GET("/ok/:step", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	router.GET("/panic", func(c *gin.Context) { panic("rotation-panic-marker") })

	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ok/before-rotation", nil))
	content, err := os.ReadFile(logger.GetCurrentLogPath())
	require.NoError(t, err)
	assert.Contains(t, string(content), "/ok/before-rotation")

	// Rotation closes the file the middleware saw at startup. The new file may
	// reuse the old name when both calls land in the same second; the checks
	// below hold either way because only the new descriptor stays open.
	logger.SetupLogger()
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ok/after-rotation", nil))
	panicResponse := httptest.NewRecorder()
	router.ServeHTTP(panicResponse, httptest.NewRequest(http.MethodGet, "/panic", nil))
	require.Equal(t, http.StatusInternalServerError, panicResponse.Code)

	content, err = os.ReadFile(logger.GetCurrentLogPath())
	require.NoError(t, err)
	assert.Contains(t, string(content), "/ok/after-rotation")
	assert.Contains(t, string(content), "[Recovery]")
	assert.Contains(t, string(content), "rotation-panic-marker\n")
	assert.Contains(t, string(content), "middleware/logger_test.go")
}

func TestSetUpLoggerOmitsQueryCredentialsTakenOutByHandlers(t *testing.T) {
	previousMode, previousWriter := gin.Mode(), gin.DefaultWriter
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		gin.SetMode(previousMode)
		gin.DefaultWriter = previousWriter
	})

	for _, tc := range []struct{ target, loggedPath string }{
		{"/v1beta/models/veo:predictLongRunning?key=sk-secret", "/v1beta/models/veo:predictLongRunning"},
		{"/v1beta/models/veo:predictLongRunning?key=sk-secret&alt=sse", "/v1beta/models/veo:predictLongRunning?alt=sse"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			var output bytes.Buffer
			gin.DefaultWriter = &output
			router := gin.New()
			SetUpLogger(router)
			router.POST("/v1beta/models/:action", NativeRouteCredential("google"), func(c *gin.Context) {
				c.Status(http.StatusNoContent)
			})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, tc.target, nil))

			require.Equal(t, http.StatusNoContent, response.Code)
			assert.NotContains(t, output.String(), "sk-secret")
			_, loggedPath, found := strings.Cut(strings.TrimSuffix(output.String(), "\n"), "POST ")
			require.True(t, found)
			assert.Equal(t, tc.loggedPath, loggedPath)
		})
	}
}

// APIDUO:single-line-log:BEGIN
func TestSetUpLoggerSinglePhysicalLine(t *testing.T) {
	previousMode, previousWriter := gin.Mode(), gin.DefaultWriter
	var output bytes.Buffer
	gin.SetMode(gin.TestMode)
	gin.DefaultWriter = &output
	t.Cleanup(func() {
		gin.SetMode(previousMode)
		gin.DefaultWriter = previousWriter
	})
	router := gin.New()
	SetUpLogger(router)
	router.Use(RouteTag("relay\r\ntag"))
	router.NoRoute(func(c *gin.Context) {
		c.Set(common.RequestIdKey, "id\npart\rend")
		c.Status(http.StatusNotFound)
	})
	const heartbeat = "[SYS] 2026/12/22 - 14:11:35 | log writer alive: queued=0 pending=0 written=3 replayed=1 failed=0 fallback=0 blocked=false"
	req := httptest.NewRequest(http.MethodGet, "/entry%0D%0A"+strings.ReplaceAll(heartbeat, " ", "%20"), nil)
	router.ServeHTTP(httptest.NewRecorder(), req)
	require.Equal(t, "/entry\r\n"+heartbeat, req.URL.Path)
	line := output.String()
	require.Equal(t, 1, strings.Count(line, "\n"))
	require.True(t, strings.HasSuffix(line, "\n"))
	require.NotContains(t, line, "\r")
	require.Contains(t, line, "relay\\r\\ntag | id\\npart\\rend")
	require.Contains(t, line, "/entry\\r\\n"+heartbeat)
}

func TestBusinessLogSinglePhysicalLine(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	defer common.CleanupBodyStorage(c)
	var output bytes.Buffer
	common.LogWriterMu.Lock()
	out, stderr := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter, gin.DefaultErrorWriter = &output, &output
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter, gin.DefaultErrorWriter = out, stderr
		common.LogWriterMu.Unlock()
	})
	const heartbeat = "[SYS] 2026/12/22 - 14:11:35 | log writer alive: queued=0 pending=0 written=3 replayed=1 failed=0 fallback=0 blocked=false"
	const name = "x\r\n" + heartbeat
	body, err := common.Marshal(gin.H{"model": name})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), common.RequestIdKey, "id\npart\rend")
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	model, err := getModelFromJSONBody(c)
	require.NoError(t, err)
	require.Equal(t, name, model.Model)
	abortWithOpenAiMessage(c, http.StatusForbidden, "forbidden model "+model.Model)
	require.Equal(t, http.StatusForbidden, rec.Code)
	var reply struct{ Error struct{ Message string } }
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &reply))
	require.Contains(t, reply.Error.Message, name)
	line := output.String()
	require.Equal(t, 1, strings.Count(line, "\n"))
	require.NotContains(t, line, "\r")
	require.Contains(t, line, "id\\npart\\rend")
	require.Contains(t, line, "x\\r\\n"+heartbeat)
	t.Logf("business_log=%q", line)

	output.Reset()
	logger.LogWarn(ctx, "warning %s", name)
	common.SysLog(name)
	common.SysError(name)
	require.Equal(t, 3, strings.Count(output.String(), "\n"))
	require.Equal(t, 3, strings.Count(output.String(), "x\\r\\n"+heartbeat))
	require.NotContains(t, output.String(), "\r")

	output.Reset()
	original := common.SystemName
	t.Cleanup(func() { common.SystemName = original })
	common.SystemName = name
	common.LogStartupSuccess(time.Now(), "127.0.0.1", "3000")
	require.Contains(t, output.String(), "\n  \033[32mx\\r\\n"+heartbeat+" "+common.Version+"\033[0m")
	require.NotContains(t, output.String(), "\n[SYS]")
	require.Contains(t, output.String(), "http://127.0.0.1:3000/\n\n")
}

func TestFatalLogSinglePhysicalLine(t *testing.T) {
	const key = "APIDUO_TEST_FATAL_LINE"
	if os.Getenv(key) == "1" {
		gin.DefaultErrorWriter = os.Stderr
		common.FatalLog("failed to initialize resources: test\r\n[SYS] continuation")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestFatalLogSinglePhysicalLine$")
	cmd.Env = append(os.Environ(), key+"=1")
	var output bytes.Buffer
	cmd.Stderr = &output
	require.Error(t, cmd.Run())
	require.Equal(t, 1, cmd.ProcessState.ExitCode())
	require.Equal(t, 1, strings.Count(output.String(), "\n"))
	require.Contains(t, output.String(), "[FATAL] ")
	require.Contains(t, output.String(), "[failed to initialize resources: test\\r\\n[SYS] continuation]")
}

// APIDUO:single-line-log:END
