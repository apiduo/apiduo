package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAuditTokenMutationClickHouse(t *testing.T) {
	dsn := os.Getenv("AUDIT_CLICKHOUSE_DSN")
	if dsn == "" {
		t.Skip("AUDIT_CLICKHOUSE_DSN not configured")
	}
	owner, _ := setupAccessTokenAudit(t)
	_, credential := createAccessTokenTestSession(t, owner.Id, "audit-mutation")
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.AuditOutbox{}))
	logDB, isolated := newAuditTestDatabase(t, "clickhouse", dsn)
	t.Setenv("LOG_SQL_DSN", isolated)
	useLogExportDatabases(t, db, logDB, common.DatabaseTypeSQLite, common.DatabaseTypeClickHouse)
	require.NoError(t, model.MigrateAuditLogs())
	r := gin.New()
	r.Use(middleware.RequestId())
	group := r.Group("/api/token", middleware.UserAuth(), middleware.TokenOperationAudit())
	group.POST("/", AddToken)
	group.PUT("/", UpdateToken)
	group.DELETE("/:id", DeleteToken)
	group.POST("/batch", DeleteTokenBatch)
	call := func(method, path, body, action string, success bool) model.AuditLog {
		t.Helper()
		resp := accessTokenRequest(r, method, "/api/token"+path, credential, "", body)
		var result tokenAPIResponse
		require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &result))
		require.Equal(t, success, result.Success, result.Message)
		id := resp.Header().Get(common.RequestIdKey)
		require.NotEmpty(t, id)
		var intents []model.AuditOutbox
		require.NoError(t, db.Where("delivered_at = 0").Find(&intents).Error)
		require.Len(t, intents, 1)
		var entry model.AuditLog
		require.NoError(t, common.UnmarshalJsonStr(intents[0].Payload, &entry))
		assert.Equal(t, id, entry.RequestId)
		assert.Equal(t, owner.Id, entry.UserId)
		assert.Equal(t, action, entry.Action)
		assert.Equal(t, success, entry.Success)
		assert.NotContains(t, intents[0].Payload, credential)
		assert.NotContains(t, intents[0].Payload, "private-input")
		require.NoError(t, model.FlushAuditOutbox())
		entries, n, err := model.GetAuditLogs(model.AuditLogFilter{RequestId: id}, 0, 10, common.RoleRootUser)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		require.Len(t, entries, 1)
		require.Equal(t, entry.EventId, entries[0].EventId)
		return entry
	}
	create := `{"name":"created","key":"private-input","unlimited_quota":true,"expired_time":-1}`
	event := call("POST", "/", create, "token.create", true)
	var token model.Token
	require.NoError(t, db.First(&token).Error)
	require.NotEmpty(t, token.Key)
	data, err := common.Marshal(event.Other.Op.Params)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"id":%d,"name":"created"}`, token.Id), string(data))
	call("PUT", "/", fmt.Sprintf(`{"id":%d,"name":"renamed","expired_time":-1,"unlimited_quota":true}`, token.Id), "token.update", true)
	event = call("PUT", "/?status_only=true", fmt.Sprintf(`{"id":%d,"status":2}`, token.Id), "token.status_update", true)
	data, err = common.Marshal(event.Other.Op.Params)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"id":%d,"name":"renamed","from":1,"to":2}`, token.Id), string(data))
	require.NoError(t, db.Exec("CREATE TRIGGER fail_success BEFORE INSERT ON audit_outbox WHEN json_extract(NEW.payload,'$.success')=1 BEGIN SELECT RAISE(ABORT,'failed intent'); END").Error)
	call("DELETE", fmt.Sprint("/", token.Id), "", "token.delete", false)
	call("POST", "/", create, "token.create", false)
	var count int64
	require.NoError(t, db.Model(&model.Token{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, db.Exec("DROP TRIGGER fail_success").Error)
	call("DELETE", fmt.Sprint("/", token.Id), "", "token.delete", true)
	call("POST", "/", create, "token.create", true)
	var next model.Token
	require.NoError(t, db.First(&next).Error)
	event = call("POST", "/batch", fmt.Sprintf(`{"ids":[%d]}`, next.Id), "token.delete_batch", true)
	data, err = common.Marshal(event.Other.Op.Params)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"total":1,"count":1,"requested_ids":[%d]}`, next.Id), string(data))
	require.NoError(t, db.Model(&model.Token{}).Count(&count).Error)
	require.Zero(t, count)
	var intents []model.AuditOutbox
	require.NoError(t, db.Find(&intents).Error)
	for _, intent := range intents {
		assert.NotContains(t, intent.Payload, token.Key)
		assert.NotContains(t, intent.Payload, next.Key)
	}
}

func TestAuditTokenConcurrentMutations(t *testing.T) {
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite}, {"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL}, {"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL}, {"clickhouse", "AUDIT_CLICKHOUSE_DSN", common.DatabaseTypeClickHouse},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			logs, isolated := newAuditTestDatabase(t, tc.kind, dsn)
			db, mainType := logs, tc.typ
			if tc.kind == "clickhouse" {
				db, _ = newAuditTestDatabase(t, "sqlite", "")
				mainType = common.DatabaseTypeSQLite
				t.Setenv("LOG_SQL_DSN", isolated)
			}
			useLogExportDatabases(t, db, logs, mainType, tc.typ)
			old := common.BatchUpdateEnabled
			common.BatchUpdateEnabled = false
			t.Cleanup(func() { common.BatchUpdateEnabled = old })
			require.NoError(t, db.AutoMigrate(&model.Token{}, &model.AuditOutbox{}))
			require.NoError(t, model.MigrateAuditLogs())
			r := gin.New()
			r.Use(middleware.RequestId(), func(c *gin.Context) { c.Set("id", 1); c.Set("username", "owner"); c.Set("role", common.RoleCommonUser) })
			r.PUT("/api/token/", middleware.TokenOperationAudit(), UpdateToken)
			for _, scenario := range []string{"status", "rename", "omit", "quota-conflict", "exhausted", "expired"} {
				t.Run(scenario, func(t *testing.T) {
					token := model.Token{UserId: 1, Name: "before", Key: "fixture-" + scenario, ExpiredTime: -1, RemainQuota: 100, Status: common.TokenStatusEnabled}
					require.NoError(t, db.Create(&token).Error)
					const hook = "pause-token-read"
					ready, resume := make(chan struct{}), make(chan struct{})
					var once sync.Once
					require.NoError(t, db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
						if tx.Statement.Table == "tokens" {
							once.Do(func() { close(ready); <-resume })
						}
					}))
					t.Cleanup(func() { assert.NoError(t, db.Callback().Query().Remove(hook)) })
					url := "/api/token/"
					body := fmt.Sprintf(`{"id":%d,"name":"renamed","remain_quota":100,"allow_user_quota_query":false}`, token.Id)
					switch scenario {
					case "status", "exhausted", "expired":
						url += "?status_only=true"
						desired := common.TokenStatusEnabled
						if scenario == "status" {
							desired = common.TokenStatusDisabled
						}
						body = fmt.Sprintf(`{"id":%d,"status":%d}`, token.Id, desired)
					case "omit":
						body = fmt.Sprintf(`{"id":%d,"name":"renamed"}`, token.Id)
					case "quota-conflict":
						body = fmt.Sprintf(`{"id":%d,"remain_quota":150}`, token.Id)
					}
					req := httptest.NewRequest("PUT", url, strings.NewReader(body))
					rec := httptest.NewRecorder()
					done := make(chan struct{})
					go func() { defer close(done); r.ServeHTTP(rec, req) }()
					select {
					case <-ready:
					case <-done:
						t.Fatal("mutation did not read token")
					}
					delta := 20
					if scenario == "exhausted" {
						delta = 100
					}
					debitErr := model.DecreaseTokenQuota(token.Id, token.Key, delta)
					update := map[string]any{"allow_user_quota_query": true}
					if scenario == "expired" {
						update["expired_time"] = 1
					}
					if scenario == "status" {
						update["name"] = "current"
					}
					updateErr := db.Model(&token).Updates(update).Error
					close(resume)
					<-done
					require.NoError(t, debitErr)
					require.NoError(t, updateErr)
					var reply tokenAPIResponse
					require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &reply))
					success := scenario == "status" || scenario == "rename" || scenario == "omit"
					require.Equal(t, success, reply.Success, reply.Message)
					var saved model.Token
					require.NoError(t, db.First(&saved, token.Id).Error)
					assert.Equal(t, 100-delta, saved.RemainQuota)
					assert.Equal(t, delta, saved.UsedQuota)
					assert.True(t, saved.AllowUserQuotaQuery)
					if tc.kind == "clickhouse" {
						require.NoError(t, model.FlushAuditOutbox())
					}
					rows, _, err := model.GetAuditLogs(model.AuditLogFilter{RequestId: rec.Header().Get(common.RequestIdKey)}, 0, 3, common.RoleRootUser)
					require.NoError(t, err)
					require.Len(t, rows, 1)
					require.Equal(t, success, rows[0].Success)
					encoded, err := common.Marshal(rows[0].Other.Op.Params)
					require.NoError(t, err)
					if scenario == "status" {
						assert.Equal(t, common.TokenStatusDisabled, saved.Status)
						assert.JSONEq(t, fmt.Sprintf(`{"id":%d,"name":"current","from":1,"to":2}`, token.Id), string(encoded))
					} else if success {
						assert.Equal(t, "renamed", saved.Name)
						assert.JSONEq(t, fmt.Sprintf(`{"id":%d,"name":"renamed","changed_fields":["name"]}`, token.Id), string(encoded))
					} else {
						assert.NotContains(t, string(encoded), "changed_fields")
					}
				})
			}
		})
	}
}

type denyTokenInvalidation struct{}

func (denyTokenInvalidation) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	if cmd.Name() == "set" || cmd.Name() == "del" {
		return ctx, errors.New("read only")
	}
	return ctx, nil
}
func (denyTokenInvalidation) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (denyTokenInvalidation) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (denyTokenInvalidation) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func TestAuditTokenEditVersionAndCacheRevocation(t *testing.T) {
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite}, {"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL}, {"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL}, {"clickhouse", "AUDIT_CLICKHOUSE_DSN", common.DatabaseTypeClickHouse},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env)
			}
			logs, isolated := newAuditTestDatabase(t, tc.kind, dsn)
			db, mainType := logs, tc.typ
			if tc.kind == "clickhouse" {
				db, _ = newAuditTestDatabase(t, "sqlite", "")
				mainType = common.DatabaseTypeSQLite
				t.Setenv("LOG_SQL_DSN", isolated)
			}
			useLogExportDatabases(t, db, logs, mainType, tc.typ)
			require.NoError(t, db.AutoMigrate(&model.Token{}, &model.AuditOutbox{}))
			require.NoError(t, model.MigrateAuditLogs())
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			r := gin.New()
			r.Use(middleware.RequestId(), func(c *gin.Context) { c.Set("id", 1); c.Set("username", "owner"); c.Set("role", common.RoleCommonUser) })
			g := r.Group("/api/token", middleware.TokenOperationAudit())
			g.GET("/:id", GetToken)
			g.PUT("/", UpdateToken)
			g.DELETE("/:id", DeleteToken)
			g.POST("/batch", DeleteTokenBatch)
			token := model.Token{UserId: 1, Name: "original", Key: "sk-change-me", ExpiredTime: -1, RemainQuota: 100, Status: common.TokenStatusEnabled}
			require.NoError(t, db.Create(&token).Error)
			path := fmt.Sprintf("/api/token/%d", token.Id)
			readVersion := func() string {
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
				var result struct {
					Data struct {
						Version string `json:"edit_version"`
					} `json:"data"`
				}
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
				require.NotEmpty(t, result.Data.Version)
				return result.Data.Version
			}
			write := func(method, url, body string, success bool) string {
				t.Helper()
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, httptest.NewRequest(method, url, strings.NewReader(body)))
				var result tokenAPIResponse
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
				require.Equal(t, success, result.Success, result.Message)
				if tc.kind == "clickhouse" {
					require.NoError(t, model.FlushAuditOutbox())
				}
				events, _, err := model.GetAuditLogs(model.AuditLogFilter{RequestId: rec.Header().Get(common.RequestIdKey)}, 0, 10, common.RoleRootUser)
				require.NoError(t, err)
				require.Len(t, events, 1)
				require.Equal(t, success, events[0].Success)
				return result.Message
			}
			stale := readVersion()
			require.NoError(t, db.Model(&token).Updates(map[string]any{"remain_quota": 80, "used_quota": 20, "model_limits_enabled": true, "model_limits": "restricted", "group": "limited"}).Error)
			old := fmt.Sprintf(`{"id":%d,"name":"stale","remain_quota":100,"unlimited_quota":false,"group":"default","model_limits_enabled":false,"model_limits":"","expired_time":-1}`, token.Id)
			require.Equal(t, "Conflict", write("PUT", "/api/token/", old, false))
			require.Equal(t, "Conflict", write("PUT", "/api/token/", fmt.Sprintf(`{"id":%d,"name":"stale","expected_version":"%s"}`, token.Id, stale), false))
			write("PUT", "/api/token/", fmt.Sprintf(`{"id":%d,"name":"safe"}`, token.Id), true)
			var saved model.Token
			require.NoError(t, db.First(&saved, token.Id).Error)
			assert.Equal(t, 80, saved.RemainQuota)
			assert.True(t, saved.ModelLimitsEnabled)
			assert.Equal(t, "limited", saved.Group)
			fresh := readVersion()
			write("PUT", "/api/token/", fmt.Sprintf(`{"id":%d,"expected_version":"%s","remain_quota":135}`, token.Id, fresh), true)
			require.NoError(t, db.First(&saved, token.Id).Error)
			assert.Equal(t, 135, saved.RemainQuota)
			// 初始化 GetTokenByKey 使用的主库方言列名，并还原独立日志库。
			t.Setenv("LOG_SQL_DSN", "")
			require.NoError(t, model.InitLogDB())
			model.LOG_DB = logs
			common.SetLogDatabaseType(tc.typ)
			if tc.kind == "clickhouse" {
				t.Setenv("LOG_SQL_DSN", isolated)
			}
			server := miniredis.RunT(t)
			oldRDB := common.RDB
			common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			common.RedisEnabled = true
			t.Cleanup(func() { common.RedisEnabled = false; common.RDB.Close(); common.RDB = oldRDB })
			_, err = model.GetTokenByKey(token.Key, false)
			require.NoError(t, err)
			require.NoError(t, db.Model(&token).Update("name", "database-only").Error)
			common.RDB.AddHook(denyTokenInvalidation{})
			require.Error(t, (&model.Token{Id: token.Id}).Delete())
			write("DELETE", path, "", false)
			write("POST", "/api/token/batch", fmt.Sprintf(`{"ids":[%d]}`, token.Id), false)
			cached, err := model.GetTokenByKey(token.Key, false)
			require.NoError(t, err)
			assert.Equal(t, "safe", cached.Name)
			require.NoError(t, db.First(&saved, token.Id).Error)
			assert.Equal(t, "database-only", saved.Name)
			// 恢复写权限后，删除必须同时撤销旧缓存和数据库凭据。
			require.NoError(t, common.RDB.Close())
			common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			write("DELETE", path, "", true)
			server.FastForward(time.Minute)
			_, err = model.GetTokenByKey(token.Key, false)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			batch := []model.Token{
				{UserId: 1, Name: "first", Key: "sk-change-me-first", ExpiredTime: -1, RemainQuota: 10},
				{UserId: 1, Name: "second", Key: "sk-change-me-second", ExpiredTime: -1, RemainQuota: 10},
			}
			require.NoError(t, db.Create(&batch).Error)
			for _, item := range batch {
				_, err = model.GetTokenByKey(item.Key, false)
				require.NoError(t, err)
			}
			write("POST", "/api/token/batch", fmt.Sprintf(`{"ids":[%d,%d]}`, batch[0].Id, batch[1].Id), true)
			server.FastForward(time.Minute)
			for _, item := range batch {
				_, err = model.GetTokenByKey(item.Key, false)
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
		})
	}
}

func TestAuditTokenFiniteQuotaAfterMerge(t *testing.T) {
	for _, tc := range []struct {
		name        string
		stored      int
		patch, want string
		ok          bool
	}{
		{"stored-too-large", maxTokenQuota() + 1, "", "Quota value exceeds valid range", false},
		{"stored-negative", -1, "", "Quota value cannot be negative", false},
		{"valid", 15, "", "", true},
		{"zero", maxTokenQuota() + 1, `,"remain_quota":0`, "", true},
		{"negative", 15, `,"remain_quota":-1`, "Quota value cannot be negative", false},
		{"explicit-too-large", 15, fmt.Sprintf(`,"remain_quota":%d`, maxTokenQuota()+1), "Quota value exceeds valid range", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTokenControllerTestDB(t)
			token := seedToken(t, db, 1, "quota", "sk-change-me")
			require.NoError(t, db.Model(token).Update("remain_quota", tc.stored).Error)
			current, err := model.GetTokenByIds(token.Id, 1)
			require.NoError(t, err)
			body := fmt.Sprintf(`{"id":%d,"unlimited_quota":false,"expected_version":"%s"%s}`, token.Id, current.EditVersion(), tc.patch)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Set("id", 1)
			c.Request = httptest.NewRequest("PUT", "/api/token/", strings.NewReader(body))
			UpdateToken(c)
			reply := decodeAPIResponse(t, rec)
			require.Equal(t, tc.ok, reply.Success, reply.Message)
			if !tc.ok {
				assert.Contains(t, reply.Message, tc.want)
			}
			saved, err := model.GetTokenByIds(token.Id, 1)
			require.NoError(t, err)
			assert.Equal(t, !tc.ok, saved.UnlimitedQuota)
			want := tc.stored
			if tc.name == "zero" {
				want = 0
			}
			assert.Equal(t, want, saved.RemainQuota)
		})
	}
}

func TestUpdateTokenModelLimitsAndRestoreAuto(t *testing.T) {
	require.NoError(t, i18n.Init())
	configureTokenAutoGroupsTest(t, "5", `["vip","default"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	token := seedToken(t, model.DB, user.Id, "restricted", "test-permissions")
	token.Group = "auto"
	token.ModelLimits = "A,B"
	token.ModelLimitsEnabled = false
	require.NoError(t, token.SetAutoGroups([]string{"revoked"}))
	require.NoError(t, model.DB.Save(token).Error)
	before, _ := gin.CreateTestContext(httptest.NewRecorder())
	require.NoError(t, middleware.SetupContextForToken(before, token))
	require.Empty(t, service.GetRequestAutoGroups(before, user.Group))
	current, err := model.GetTokenByIds(token.Id, user.Id)
	require.NoError(t, err)
	request := map[string]any{"id": token.Id, "expected_version": current.EditVersion(), "model_limits_enabled": true, "model_limits": "A", "auto_groups": []string{}}
	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, "PUT", "/api/token/", request, user.Id)
	UpdateToken(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	after, err := model.GetTokenByIds(token.Id, user.Id)
	require.NoError(t, err)
	require.Empty(t, after.AutoGroups)
	require.True(t, after.ModelLimitsEnabled)
	r := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(r)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"B"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	require.NoError(t, middleware.SetupContextForToken(c, after))
	require.Equal(t, []string{"vip", "default"}, service.GetRequestAutoGroups(c, user.Group))
	require.True(t, middleware.TokenModelLimitAllows(after.GetModelLimitsMap(), "A"))
	middleware.Distribute()(c)
	require.True(t, c.IsAborted())
	require.Equal(t, 403, r.Code, r.Body.String())
}
