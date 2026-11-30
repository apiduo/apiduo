package controller

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
)

func channelWithAdvancedAsync(t *testing.T, raw string) *model.Channel {
	t.Helper()
	return &model.Channel{OtherSettings: `{"advanced_async":` + raw + `}`}
}

// TestValidateBuiltinUpstreamRejectsUnknownDriver 钉住"未知驱动在保存时就失败"。
// 若放行，错误会在第一次出图时报成 upstream_prepare_failed，运营会去查客户
// 的图片，而真正的原因是渠道里写了一个不存在的驱动名。
func TestValidateBuiltinUpstreamRejectsUnknownDriver(t *testing.T) {
	channel := channelWithAdvancedAsync(t, `{"enabled":true,"upstream":"not-a-driver"}`)
	err := validateBuiltinUpstream(channel)
	if err == nil {
		t.Fatal("unknown upstream must be rejected at save time")
	}
	if !strings.Contains(err.Error(), "not-a-driver") {
		t.Fatalf("error must name the driver, got: %v", err)
	}
}

// TestValidateBuiltinUpstreamRejectsIncompleteConfig 钉住驱动自己的校验会被调用。
// mps 没有桶就跑不起来，这件事必须在保存时说，而不是等到提交前的上传。
func TestValidateBuiltinUpstreamRejectsIncompleteConfig(t *testing.T) {
	channel := channelWithAdvancedAsync(t, `{"enabled":true,"upstream":"mps","upstream_config":{"region":"ap-guangzhou"}}`)
	err := validateBuiltinUpstream(channel)
	if err == nil {
		t.Fatal("a driver config without a bucket must be rejected")
	}
	if !strings.Contains(err.Error(), "bucket") {
		t.Fatalf("error must point at the missing field, got: %v", err)
	}
}

func TestValidateBuiltinUpstreamAcceptsCompleteConfig(t *testing.T) {
	channel := channelWithAdvancedAsync(t, `{"enabled":true,"upstream":"mps","upstream_config":{"bucket":"chaofen-1436636638","region":"ap-guangzhou"}}`)
	if err := validateBuiltinUpstream(channel); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

// TestValidateBuiltinUpstreamIgnoresCustomChannels 是"零影响"的回归锁：
// 没配 upstream 的渠道（现有的全部异步渠道）必须原样通过。
func TestValidateBuiltinUpstreamIgnoresCustomChannels(t *testing.T) {
	channel := channelWithAdvancedAsync(t, `{"enabled":true,"submit":{"upstream_path":"https://example.com"}}`)
	if err := validateBuiltinUpstream(channel); err != nil {
		t.Fatalf("a custom channel must not be affected: %v", err)
	}
	if err := validateBuiltinUpstream(&model.Channel{OtherSettings: `{}`}); err != nil {
		t.Fatalf("a channel without async settings must not be affected: %v", err)
	}
}
