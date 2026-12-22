package router

import (
	"bytes"
	// APIDUO:billing-recovery:BEGIN
	"context"
	"database/sql"
	"github.com/QuantumNous/new-api/service"
	"gorm.io/gorm"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
	// APIDUO:billing-recovery:END
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaykitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFileUploadChargesQuotaAndEnforcesLimits covers the guard rails that stop
// the relay from becoming free storage: the charge is taken per started
// megabyte before the upload leaves the gateway, and both the rolling upload
// window and the held-bytes ceiling refuse before a provider is contacted.
func TestFileUploadChargesQuotaAndEnforcesLimits(t *testing.T) {
	// APIDUO:billing-recovery:BEGIN
	testFileUploadReservation(t, "normal")
}
func TestFileUploadReservationReceipt(t *testing.T) {
	for _, mode := range []string{"lost", "prior", "rollback", "insufficient"} {
		t.Run(mode, func(t *testing.T) { testFileUploadReservation(t, mode) })
	}
}

type uploadBatchPool struct {
	gorm.ConnPool
	pool  *sql.DB
	armed atomic.Bool
}
type uploadBatchTx struct {
	*sql.Tx
	parent *uploadBatchPool
}

func (p *uploadBatchPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &uploadBatchTx{tx, p}, nil
}
func (tx *uploadBatchTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	if tx.parent.armed.CompareAndSwap(true, false) {
		return context.DeadlineExceeded
	}
	return nil
}

func testFileUploadReservation(t *testing.T, mode string) {
	var calls atomic.Int32
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
	batch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = mode == "prior"
	t.Cleanup(func() { common.BatchUpdateEnabled = batch })
	// APIDUO:billing-recovery:END
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.FileObject{}, &model.Channel{}))
	// APIDUO:billing-recovery:BEGIN
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}))
	// APIDUO:billing-recovery:END

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// APIDUO:billing-recovery:BEGIN
		calls.Add(1)
		// APIDUO:billing-recovery:END
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"file-up-q","object":"file","bytes":11,"created_at":1700000000,"filename":"n.txt","purpose":"file-extract"}`))
	}))
	defer upstream.Close()

	settings := system_setting.GetFileRelaySetting()
	original := *settings
	t.Cleanup(func() { *settings = original })
	*settings = system_setting.FileRelaySetting{Enabled: true, QuotaPerMB: 1000}

	user := model.User{Username: "quota-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100000}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{
		UserId:      user.Id,
		Key:         "quotakey",
		Status:      common.TokenStatusEnabled,
		ExpiredTime: -1,
		RemainQuota: 10000,
	}
	require.NoError(t, model.DB.Create(&token).Error)

	channel := &model.Channel{
		Type:   constant.ChannelTypeOpenAI,
		Key:    "sk-up",
		Status: common.ChannelStatusEnabled,
		Group:  "default",
		Models: "gpt-4o,@files/upload/file-extract",
	}
	base := upstream.URL
	channel.BaseURL = &base
	channel.SetOtherSettings(relaykitdto.ChannelOtherSettings{
		FileRelay: &relaykitdto.ChannelFileRelayConfig{},
	})
	require.NoError(t, channel.Insert())

	engine := gin.New()
	// APIDUO:billing-recovery:BEGIN
	engine.Use(func(c *gin.Context) { c.Set(common.RequestIdKey, "file-attempt"); c.Next() })
	// APIDUO:billing-recovery:END
	SetRelayRouter(engine)

	upload := func() *httptest.ResponseRecorder {
		var buffer bytes.Buffer
		writer := multipart.NewWriter(&buffer)
		part, err := writer.CreateFormFile("file", "n.txt")
		require.NoError(t, err)
		_, err = part.Write([]byte("hello world"))
		require.NoError(t, err)
		require.NoError(t, writer.WriteField("purpose", "file-extract"))
		require.NoError(t, writer.Close())

		request := httptest.NewRequest(http.MethodPost, "/v1/files", &buffer)
		request.Header.Set("Authorization", "Bearer quotakey")
		request.Header.Set("Content-Type", writer.FormDataContentType())
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		return recorder
	}

	// APIDUO:billing-recovery:BEGIN
	if mode != "normal" {
		db := model.DB
		pool, err := db.DB()
		require.NoError(t, err)
		driver := &uploadBatchPool{ConnPool: pool, pool: pool}
		model.DB = db.Session(&gorm.Session{Context: t.Context(), NewDB: true})
		model.DB.Statement.ConnPool = driver
		defer func() { model.DB = db }()
		if mode == "prior" {
			require.NoError(t, model.SettleTokenDelta(user.Id, token.Id, token.Key, -30))
		}
		if mode == "insufficient" {
			require.NoError(t, db.Model(&token).Update("remain_quota", 500).Error)
		}
		var fired atomic.Bool
		require.NoError(t, db.Callback().Update().After("gorm:update").Before("gorm:commit_or_rollback_transaction").Register("upload_reservation_fault", func(tx *gorm.DB) {
			if tx.Statement.Table == "tokens" && tx.RowsAffected == 1 && fired.CompareAndSwap(false, true) {
				if mode == "rollback" {
					tx.AddError(context.DeadlineExceeded)
				} else if mode != "insufficient" {
					driver.armed.Store(true)
				}
			}
		}))
		failed := upload()
		if mode == "insufficient" {
			require.Equal(t, 402, failed.Code, failed.Body.String())
		} else {
			require.True(t, fired.Load())
			require.Equal(t, 500, failed.Code, failed.Body.String())
		}
		require.Zero(t, calls.Load())
		require.NoError(t, db.First(&token, token.Id).Error)
		require.NoError(t, db.First(&user, user.Id).Error)
		require.Equal(t, 100000, user.Quota)
		var n int64
		require.NoError(t, db.Model(&model.Log{}).Where("type=?", model.LogTypeConsume).Count(&n).Error)
		require.Zero(t, n)
		if mode == "lost" || mode == "prior" {
			files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
			require.NoError(t, err)
			require.Len(t, files, 1)
			data, err := os.ReadFile(files[0])
			require.NoError(t, err)
			require.Contains(t, string(data), "file-attempt")
			require.NotContains(t, string(data), token.Key)
			require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
			_, err = service.RunBillingIssueForPeriod(t.Context(), "2025-11")
			require.ErrorContains(t, err, "gap")
			_, end, err := service.BillingPeriodBounds("2025-11")
			require.NoError(t, err)
			_, err = service.StartLogCleanupTask(end)
			require.ErrorContains(t, err, "pending log writes")
			if mode == "prior" {
				require.Contains(t, string(data), "phase=prior_batch")
				require.Contains(t, string(data), "batch_delta=-30")
				require.Contains(t, string(data), "attempted=0")
				require.Equal(t, 9970, token.RemainQuota)
				require.NoError(t, model.FlushSubmissionToken(token.Id))
			} else {
				require.Contains(t, string(data), "phase=file_token_reservation")
				require.Contains(t, string(data), "quota=1000")
				require.Equal(t, 9000, token.RemainQuota)
				require.Equal(t, 1000, token.UsedQuota)
				require.NoError(t, model.SettleTokenDelta(user.Id, token.Id, token.Key, 1000))
			}
			require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
			require.NoError(t, model.StartLogWriter())
		} else if mode == "rollback" {
			require.Equal(t, 10000, token.RemainQuota)
		} else {
			require.NoError(t, db.Model(&token).Update("remain_quota", 10000).Error)
		}
		require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
		require.Equal(t, http.StatusOK, upload().Code)
		require.EqualValues(t, 1, calls.Load())
		require.NoError(t, model.FlushSubmissionWallet(user.Id))
		require.NoError(t, db.First(&token, token.Id).Error)
		require.NoError(t, db.First(&user, user.Id).Error)
		require.Equal(t, 99000, user.Quota)
		if mode == "prior" {
			require.Equal(t, 8970, token.RemainQuota)
		} else {
			require.Equal(t, 9000, token.RemainQuota)
		}
		return
	}
	// APIDUO:billing-recovery:END
	first := upload()
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())

	var chargedToken model.Token
	require.NoError(t, model.DB.First(&chargedToken, token.Id).Error)
	assert.Equal(t, 9000, chargedToken.RemainQuota, "11 bytes must round up to one megabyte and charge 1000")

	t.Run("rolling window rejects the next upload", func(t *testing.T) {
		*settings = system_setting.FileRelaySetting{Enabled: true, QuotaPerMB: 1000, DailyUploadLimit: 1}
		recorder := upload()
		require.Equal(t, http.StatusTooManyRequests, recorder.Code, recorder.Body.String())
		assert.Contains(t, recorder.Body.String(), "daily_upload_limit")

		var untouched model.Token
		require.NoError(t, model.DB.First(&untouched, token.Id).Error)
		assert.Equal(t, 9000, untouched.RemainQuota, "a refused upload must not reserve quota")
	})

	t.Run("held bytes ceiling rejects before contacting the provider", func(t *testing.T) {
		*settings = system_setting.FileRelaySetting{Enabled: true, QuotaPerMB: 1000, UserStorageLimitBytes: 11}
		recorder := upload()
		require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
		assert.Contains(t, recorder.Body.String(), "storage_quota_exceeded")
	})

	t.Run("master switch answers 503", func(t *testing.T) {
		*settings = system_setting.FileRelaySetting{Enabled: false}
		recorder := upload()
		require.Equal(t, http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
		assert.Contains(t, recorder.Body.String(), "file_relay_disabled")
	})
}
