package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relay/channel/advancedcustom"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func TestRunImageStepRejectsBadInputWithoutTouchingChannel(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		info *relaycommon.RelayInfo
		call advancedcustom.ImageStepCall
		want string
	}{
		{
			name: "missing relay info",
			info: nil,
			call: advancedcustom.ImageStepCall{Model: "super-resolution", Reference: "https://cdn/a.png"},
			want: "missing relay info",
		},
		{
			name: "empty model",
			info: &relaycommon.RelayInfo{},
			call: advancedcustom.ImageStepCall{Model: "   ", Reference: "https://cdn/a.png"},
			want: "model is empty",
		},
		{
			name: "missing reference",
			info: &relaycommon.RelayInfo{},
			call: advancedcustom.ImageStepCall{Model: "super-resolution"},
			want: "missing input reference",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runImageStep(ctx, tc.info, tc.call)
			if err == nil {
				t.Fatalf("runImageStep() = nil, want error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("runImageStep() = %v, want substring %q", err, tc.want)
			}
		})
	}
}

// 图片协议渠道返回 *bytes.Buffer，必须原样当请求体用 —— 再 marshal 一次会把
// 已经编码好的 multipart 变成一段 JSON 字符串。
func TestImageStepBodyKeepsReader(t *testing.T) {
	original := bytes.NewBufferString(`{"model":"x"}`)
	body, err := imageStepBody(original)
	if err != nil {
		t.Fatalf("imageStepBody() = %v", err)
	}
	if body != original {
		t.Fatal("reader must be passed through unchanged")
	}
}

func TestImageStepBodyMarshalsStruct(t *testing.T) {
	body, err := imageStepBody(map[string]string{"model": "x"})
	if err != nil {
		t.Fatalf("imageStepBody() = %v", err)
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var decoded map[string]string
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if decoded["model"] != "x" {
		t.Fatalf("body = %v", decoded)
	}
}

func TestImageStepErrorPreviewTruncates(t *testing.T) {
	long := strings.Repeat("a", 400)
	got := imageStepErrorPreview([]byte(long))
	if len(got) > 210 {
		t.Fatalf("preview length = %d, want a short preview", len(got))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("preview = %q, want a truncation marker", got)
	}
	if got := imageStepErrorPreview([]byte("  short  ")); got != "short" {
		t.Fatalf("preview = %q, want trimmed original", got)
	}
}
