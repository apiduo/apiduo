package middleware

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type routingFieldsSnapshot struct {
	modelCount  int
	modelExists bool
	modelKind   jsonValueKind
	model       string
	modelErr    string
	groupExists bool
	groupKind   jsonValueKind
	group       string
	groupErr    string
}

func snapshotRoutingFields(fields jsonRoutingFields) routingFieldsSnapshot {
	snapshot := routingFieldsSnapshot{
		modelCount:  fields.modelCount,
		modelExists: fields.model.exists,
		modelKind:   fields.model.kind,
		groupExists: fields.group.exists,
		groupKind:   fields.group.kind,
	}
	if value, err := fields.model.StringValue("model"); err != nil {
		snapshot.modelErr = err.Error()
	} else {
		snapshot.model = value
	}
	if value, err := fields.group.StringValue("group"); err != nil {
		snapshot.groupErr = err.Error()
	} else {
		snapshot.group = value
	}
	return snapshot
}

func scanRoutingFieldsInChunks(body string, chunk int) jsonRoutingFields {
	var scanner jsonRoutingFieldsScanner
	data := []byte(body)
	for len(data) > 0 {
		n := chunk
		if n > len(data) {
			n = len(data)
		}
		_, _ = scanner.Write(data[:n])
		data = data[n:]
	}
	return scanner.result()
}

func TestJSONRoutingFieldsScannerChunkIndependence(t *testing.T) {
	longKey := strings.Repeat("k", 80)
	cases := []struct {
		name string
		body string
		want routingFieldsSnapshot
	}{
		{
			name: "plain fields",
			body: `{"model":"model-a","group":"g","stream":true}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "model-a", groupExists: true, groupKind: jsonValueString, group: "g"},
		},
		{
			name: "escaped model key",
			body: `{"\u006d\u006f\u0064\u0065\u006c":"model-a"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "model-a"},
		},
		{
			name: "escaped values",
			body: `{"model":"m\u002da","group":"gr\u006fup"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m-a", groupExists: true, groupKind: jsonValueString, group: "group"},
		},
		{
			name: "escaped quotes and slashes",
			body: `{"model":"a\"b\\c","group":"g"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "a\"b\\c", groupExists: true, groupKind: jsonValueString, group: "g"},
		},
		{
			name: "surrogate pair value",
			body: `{"model":"\ud83d\ude00"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "\U0001F600"},
		},
		{
			// ojson 的字符串解码是旧路径的判据：孤立代理项解成单个 U+FFFD，
			// 顺序颠倒的代理对也只产出一个 U+FFFD（common.Unmarshal 会给两个），
			// 非法 UTF-8 原始字节按原样保留（common.Unmarshal 会替换成 U+FFFD）。
			name: "lone high surrogate value",
			body: `{"model":"\ud800"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "\ufffd"},
		},
		{
			name: "reversed surrogate pair value",
			body: `{"model":"\ude00\ud83d"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "\ufffd"},
		},
		{
			name: "raw invalid utf8 value",
			body: "{\"model\":\"\xff\"}",
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "\xff"},
		},
		{
			name: "duplicate model",
			body: `{"model":"a","model":"b"}`,
			want: routingFieldsSnapshot{modelCount: 2, modelExists: true, modelKind: jsonValueString, model: "a"},
		},
		{
			name: "duplicate model mixed spellings",
			body: `{"model":"a","\u006dodel":"b"}`,
			want: routingFieldsSnapshot{modelCount: 2, modelExists: true, modelKind: jsonValueString, model: "a"},
		},
		{
			name: "duplicate group keeps first",
			body: `{"group":"first","model":"m","group":"second"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m", groupExists: true, groupKind: jsonValueString, group: "first"},
		},
		{
			name: "nested models ignored",
			body: `{"model":"m","nested":[{"model":"x"},{"model":"y"}],"text":"\"model\":false"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m"},
		},
		{
			name: "missing group",
			body: `{"model":"m"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m"},
		},
		{
			name: "null model and group",
			body: `{"model":null,"group":null}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueNull, groupExists: true, groupKind: jsonValueNull},
		},
		{
			name: "wrong model type bool",
			body: `{"model":true}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueOther, modelErr: "field model must be a string"},
		},
		{
			name: "wrong model type object",
			body: `{"model":{"a":1}}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueOther, modelErr: "field model must be a string"},
		},
		{
			name: "wrong group type array",
			body: `{"model":"m","group":[1,2]}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m", groupExists: true, groupKind: jsonValueOther, groupErr: "field group must be a string"},
		},
		{
			name: "wrong group type number",
			body: `{"model":"m","group":1.5e3}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m", groupExists: true, groupKind: jsonValueOther, groupErr: "field group must be a string"},
		},
		{
			name: "array root",
			body: `[{"model":"m"}]`,
		},
		{
			name: "string root",
			body: `"model"`,
		},
		{
			name: "empty object",
			body: `{}`,
		},
		{
			name: "whitespace around and inside",
			body: " \n\t{ \"model\" : \"m\" ,\n \"group\" : \"g\" } \n",
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m", groupExists: true, groupKind: jsonValueString, group: "g"},
		},
		{
			name: "escaped quote in unrelated key",
			body: `{"mo\"del":"x","model":"m"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m"},
		},
		{
			name: "long unrelated key",
			body: `{"` + longKey + `":"v","model":"m"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m"},
		},
		{
			name: "nested group ignored",
			body: `{"a":{"group":"nope"},"group":"yes","model":"m"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m", groupExists: true, groupKind: jsonValueString, group: "yes"},
		},
		{
			name: "braces and escaped quotes inside skipped containers",
			body: `{"tools":[{"a":"}","b":"\"}","c":[1,{"d":"{"}]}],"model":"m","x":"],}"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m"},
		},
		{
			name: "fields after payload",
			body: `{"input":"` + strings.Repeat("data", 100) + `","model":"m","group":"g"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m", groupExists: true, groupKind: jsonValueString, group: "g"},
		},
		{
			name: "object value with trailing model",
			body: `{"tools":{"model":"inner","list":[true,false,null,{"model":"x"}]},"model":"m"}`,
			want: routingFieldsSnapshot{modelCount: 1, modelExists: true, modelKind: jsonValueString, model: "m"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := snapshotRoutingFields(scanRoutingFieldsInChunks(tc.body, len(tc.body)))
			assert.Equal(t, tc.want, want)

			for _, chunk := range []int{1, 2, 3, 5, 17, 64, len(tc.body)} {
				got := snapshotRoutingFields(scanRoutingFieldsInChunks(tc.body, chunk))
				assert.Equal(t, want, got, "chunk size %d", chunk)
			}
		})
	}
}

func TestScanRequestJSONFieldsStoragePaths(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	for _, disk := range []bool{false, true} {
		name := "memory"
		if disk {
			name = "file"
		}
		t.Run(name, func(t *testing.T) {
			common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})

			storage, err := common.CreateBodyStorage([]byte(`{"model":"m","group":"g"}`))
			require.NoError(t, err)
			t.Cleanup(func() { _ = storage.Close() })
			require.Equal(t, disk, storage.IsDisk())
			fields, err := scanRequestJSONFields(storage)
			require.NoError(t, err)
			require.Equal(t, 1, fields.modelCount)
			model, err := fields.model.StringValue("model")
			require.NoError(t, err)
			assert.Equal(t, "m", model)
			group, err := fields.group.StringValue("group")
			require.NoError(t, err)
			assert.Equal(t, "g", group)

			invalid, err := common.CreateBodyStorage([]byte(`{"model":"m"} {}`))
			require.NoError(t, err)
			t.Cleanup(func() { _ = invalid.Close() })
			_, err = scanRequestJSONFields(invalid)
			require.EqualError(t, err, "invalid JSON request body")
		})
	}
}
