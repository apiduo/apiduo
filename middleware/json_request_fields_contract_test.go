package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// getModelFromJSONBodyOnStorage runs the distributor JSON probe against body
// using either an in-memory storage or a disk-backed one that refuses Bytes()
// (the production shape above the disk threshold).
func getModelFromJSONBodyOnStorage(t *testing.T, body string, disk bool) (*ModelRequest, error) {
	t.Helper()
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	common.SetDiskCacheConfig(common.DiskCacheConfig{
		Enabled:     disk,
		ThresholdMB: 0,
		MaxSizeMB:   64,
		Path:        t.TempDir(),
	})
	storage, err := common.CreateBodyStorage([]byte(body))
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	require.Equal(t, disk, storage.IsDisk())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if disk {
		c.Set(common.KeyBodyStorage, streamedBodyStorage{storage})
	} else {
		c.Set(common.KeyBodyStorage, storage)
	}
	return getModelFromJSONBody(c)
}

// A single payload can break several rules at once. The old pipeline
// validated the whole body and counted top-level model keys before looking at
// field types, so the precedence is: invalid JSON, then duplicate model, then
// field types. Pin it for both storage paths.
func TestGetModelFromJSONBodyErrorPriority(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name:    "duplicate model wins over wrong type",
			body:    `{"model":1,"model":2}`,
			wantErr: "model must be provided once",
		},
		{
			name:    "invalid json wins over duplicate and wrong type",
			body:    `{"model":false,"model":false} {}`,
			wantErr: "invalid JSON request body",
		},
		{
			name:    "truncated body wins over duplicate",
			body:    `{"model":"a","model":"b"`,
			wantErr: "invalid JSON request body",
		},
		{
			name:    "duplicate model wins over wrong group type",
			body:    `{"model":"a","model":"b","group":[]}`,
			wantErr: "model must be provided once",
		},
		{
			name:    "wrong group type after valid model",
			body:    `{"model":"a","group":[]}`,
			wantErr: "field group must be a string",
		},
		{
			name:    "wrong group type before model",
			body:    `{"group":{},"model":"m"}`,
			wantErr: "field group must be a string",
		},
		{
			name:    "null model is allowed, group type still checked",
			body:    `{"model":null,"group":1}`,
			wantErr: "field group must be a string",
		},
		{
			name:    "escaped model spelling counts as duplicate",
			body:    `{"\u006dodel":"a","model":"b"}`,
			wantErr: "model must be provided once",
		},
		{
			name:    "wrong model type when unique",
			body:    `{"model":false,"group":"g"}`,
			wantErr: "field model must be a string",
		},
	}
	for _, disk := range []bool{false, true} {
		storageName := "memory"
		if disk {
			storageName = "file"
		}
		t.Run(storageName, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					request, err := getModelFromJSONBodyOnStorage(t, tc.body, disk)
					require.EqualError(t, err, tc.wantErr)
					assert.Nil(t, request)
				})
			}
			request, err := getModelFromJSONBodyOnStorage(t, `{"model":"m","group":"g"}`, disk)
			require.NoError(t, err)
			assert.Equal(t, &ModelRequest{Model: "m", Group: "g"}, request)
		})
	}
}

// buildJSONBodyWithMembersAt places members at an exact byte offset inside a
// valid body: `{"pad":"aaa...",` + members + `}`.
func buildJSONBodyWithMembersAt(t *testing.T, offset int, members string) string {
	t.Helper()
	const head = `{"pad":"`
	const mid = `",`
	fill := offset - len(head) - len(mid)
	require.GreaterOrEqual(t, fill, 0, "offset %d leaves no room for the pad", offset)
	body := head + strings.Repeat("a", fill) + mid + members + "}"
	require.Equal(t, offset, strings.Index(body, members), "members must start at the requested offset")
	return body
}

func boundaryOffsetsFor(members string, target int) []int {
	var out []int
	for i := 0; i < len(members); i++ {
		switch members[i] {
		case '"', '\\', '{', '}', '[', ']', ':':
			out = append(out, target-i)
		}
	}
	return out
}

// The disk path reads through ojson.ValidReader, whose window is 64 KiB
// (65536 bytes). Anything the scanner tracks can straddle that boundary; the
// chunked scanner test covers arbitrary cut points, this one pins the real
// window edges (65535/65536/65537) for keys, escapes, string closings and
// container braces.
func TestGetModelFromJSONBodyDiskWindowBoundary(t *testing.T) {
	const escapedKeyMembers = `"\u006d\u006f\u0064\u0065\u006c":"model-a","group":"g"`
	const escapedQuoteMembers = `"model":"a\"b\\c","group":"g"`
	const containerMembers = `"input":["}","\"}","{",{"k":"]"}],"model":"m","group":"g"`
	cases := []struct {
		name      string
		members   string
		wantModel string
		offsets   []int
	}{
		{
			name:      "plain fields start at window edges",
			members:   `"model":"m","group":"g"`,
			wantModel: "m",
			offsets:   []int{65535, 65536, 65537},
		},
		{
			name:      "escaped model key at window edges",
			members:   escapedKeyMembers,
			wantModel: "model-a",
			offsets:   []int{65535, 65536, 65537},
		},
		{
			name:      "escaped value quote and backslash on the boundary",
			members:   escapedQuoteMembers,
			wantModel: `a"b\c`,
			offsets:   boundaryOffsetsFor(escapedQuoteMembers, 65536),
		},
		{
			name:      "skipped containers braces on the boundary",
			members:   containerMembers,
			wantModel: "m",
			offsets:   boundaryOffsetsFor(containerMembers, 65536),
		},
	}
	for _, tc := range cases {
		for _, offset := range tc.offsets {
			t.Run(tc.name+"@"+strconv.Itoa(offset), func(t *testing.T) {
				body := buildJSONBodyWithMembersAt(t, offset, tc.members)
				for _, disk := range []bool{false, true} {
					request, err := getModelFromJSONBodyOnStorage(t, body, disk)
					require.NoError(t, err, "disk=%v", disk)
					assert.Equal(t, tc.wantModel, request.Model, "disk=%v", disk)
					assert.Equal(t, "g", request.Group, "disk=%v", disk)
				}
				// Truncating the closing brace must still be rejected as
				// invalid JSON even when the payload crosses the window edge.
				truncated := body[:len(body)-1]
				for _, disk := range []bool{false, true} {
					_, err := getModelFromJSONBodyOnStorage(t, truncated, disk)
					require.EqualError(t, err, "invalid JSON request body", "disk=%v", disk)
				}
			})
		}
	}
}

// StringValue must decode exactly like the ojson lookup the old
// getModelFromJSONBody used (ojson.Result.String). The two decoders differ on
// malformed Unicode (lone/reversed surrogates, raw invalid UTF-8 bytes), so
// the oracle is the old call itself.
func TestJSONRoutingFieldValueMatchesOjsonDecoding(t *testing.T) {
	literals := []string{
		`"plain"`,
		`""`,
		`"a\"b"`,
		`"a\\b"`,
		`"\"\\/"`,
		`"\u0041"`,
		`"\ud83d\ude00"`,
		`"\uD83D\uDE00tail"`,
		`"\ud800"`,
		`"\udc00"`,
		`"\ude00\ud83d"`,
		`"\ud83d\ud83d"`,
		`"\ud83d\ude00\ud83d\ude00"`,
		`"\u0000"`,
		`"a\u0000b"`,
		`"中文"`,
		"\"\xe4\xb8\xad\"",
		"\"\xff\"",
		"\"\xc3\"",
		"\"\xe4\xb8\"",
	}
	for _, literal := range literals {
		for _, field := range []string{"model", "group"} {
			body := `{"` + field + `":` + literal + `}`
			require.True(t, ojson.ValidBytes([]byte(body)), "literal must be valid JSON: %s", literal)

			var scanner jsonRoutingFieldsScanner
			_, _ = scanner.Write([]byte(body))
			fields := scanner.result()
			value := fields.model
			if field == "group" {
				value = fields.group
			}
			got, err := value.StringValue(field)
			require.NoError(t, err, "literal %s", literal)

			oracle := ojson.GetManyBytes([]byte(body), field)[0]
			require.Equal(t, ojson.String, oracle.Type, "literal %s", fmt.Sprintf("%q", literal))
			assert.Equal(t, oracle.String(), got, "literal %q field %s", literal, field)
		}
	}
}
