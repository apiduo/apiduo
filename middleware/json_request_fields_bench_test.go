package middleware

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// legacyJSONModelKeyCounter is the pre-single-scan implementation kept here
// only so the benchmark can measure the old and new paths side by side.
type legacyJSONModelKeyCounter struct {
	depth        int
	rootObject   bool
	inString     bool
	escaped      bool
	expectingKey bool
	isKey        bool
	key          [32]byte
	keyLen       int
	count        int
}

func (c *legacyJSONModelKeyCounter) Write(data []byte) (int, error) {
	for _, current := range data {
		if c.inString {
			if c.isKey {
				if c.keyLen < len(c.key) {
					c.key[c.keyLen] = current
				}
				c.keyLen++
			}
			if c.escaped {
				c.escaped = false
				continue
			}
			if current == '\\' {
				c.escaped = true
				continue
			}
			if current != '"' {
				continue
			}
			c.inString = false
			if c.isKey {
				var key string
				if c.keyLen <= len(c.key) && common.Unmarshal(c.key[:c.keyLen], &key) == nil && key == "model" {
					c.count++
				}
				c.expectingKey = false
				c.isKey = false
			}
			continue
		}
		switch current {
		case '"':
			c.inString = true
			c.isKey = c.rootObject && c.depth == 1 && c.expectingKey
			if c.isKey {
				c.key[0], c.keyLen = '"', 1
			}
		case '{':
			c.depth++
			if c.depth == 1 {
				c.rootObject, c.expectingKey = true, true
			}
		case '[':
			c.depth++
		case '}', ']':
			c.depth--
		case ',':
			if c.depth == 1 {
				c.expectingKey = true
			}
		}
	}
	return len(data), nil
}

func legacyJSONModelFieldValue(result ojson.Result, field string) (string, error) {
	if !result.Exists() || result.Type == ojson.Null {
		return "", nil
	}
	if result.Type != ojson.String {
		return "", fmt.Errorf("field %s must be a string", field)
	}
	return result.String(), nil
}

// legacyParseJSONRoutingFields mirrors the removed getModelFromJSONBody
// sequence: validate (and count duplicate model keys), then read the fields.
func legacyParseJSONRoutingFields(storage common.BodyStorage) (model, group string, err error) {
	var keys legacyJSONModelKeyCounter
	if storage.IsDisk() {
		reader, err := storage.NewReader()
		if err != nil {
			return "", "", err
		}
		defer reader.Close()
		valid, err := ojson.ValidReader(io.TeeReader(reader, &keys))
		if err != nil {
			return "", "", err
		}
		if !valid {
			return "", "", errors.New("invalid JSON request body")
		}
	} else {
		requestBody, err := storage.Bytes()
		if err != nil {
			return "", "", err
		}
		if !ojson.ValidBytes(requestBody) {
			return "", "", errors.New("invalid JSON request body")
		}
		_, _ = keys.Write(requestBody)
	}
	if keys.count > 1 {
		return "", "", errors.New("model must be provided once")
	}
	values, err := common.ReadBodyJSONFields(storage, "model", "group")
	if err != nil {
		return "", "", err
	}
	model, err = legacyJSONModelFieldValue(values[0], "model")
	if err != nil {
		return "", "", err
	}
	group, err = legacyJSONModelFieldValue(values[1], "group")
	if err != nil {
		return "", "", err
	}
	return model, group, nil
}

// newParseJSONRoutingFields is the single-pass replacement.
func newParseJSONRoutingFields(storage common.BodyStorage) (model, group string, err error) {
	fields, err := scanRequestJSONFields(storage)
	if err != nil {
		return "", "", err
	}
	if fields.modelCount > 1 {
		return "", "", errors.New("model must be provided once")
	}
	model, err = fields.model.StringValue("model")
	if err != nil {
		return "", "", err
	}
	group, err = fields.group.StringValue("group")
	if err != nil {
		return "", "", err
	}
	return model, group, nil
}

// benchmarkJSONBodies covers the request shapes the distributor sees: a tiny
// chat call, a rich Responses request, and 1 MiB / 8 MiB base64 image payloads.
func benchmarkJSONBodies() []struct {
	name string
	body []byte
} {
	b64 := func(size int) string {
		unit := "QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVphYmNkZWZnaGlqa2xtbm9wcXJzdHV2d3h5ejAxMjM0NTY3ODk+/"
		return strings.Repeat(unit, size/len(unit)+1)[:size]
	}
	rich := `{"model":"gpt-5.6","group":"default","stream":true,"instructions":"` +
		strings.Repeat("You are a careful assistant. ", 80) +
		`","tools":[` + strings.Repeat(`{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"q":{"type":"string"}}}},`, 40) +
		`{"type":"function","name":"done","parameters":{"type":"object"}}],"input":"` +
		strings.Repeat("Explain the request pipeline in detail. ", 80) + `"}`
	return []struct {
		name string
		body []byte
	}{
		{
			name: "small-chat",
			body: []byte(`{"model":"mock-gpt","messages":[{"role":"user","content":"ping"}],"stream":false}`),
		},
		{
			name: "responses-rich",
			body: []byte(rich),
		},
		{
			name: "image-1mb",
			body: []byte(`{"model":"image-model","group":"default","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64(1<<20) + `"}},{"type":"text","text":"describe"}]}]}`),
		},
		{
			name: "image-8mb",
			body: []byte(`{"model":"image-model","group":"default","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64(8<<20) + `"}},{"type":"text","text":"describe"}]}]}`),
		},
	}
}

func newBenchmarkStorage(b *testing.B, body []byte, disk bool) common.BodyStorage {
	b.Helper()
	storage, err := common.CreateBodyStorage(body)
	require.NoError(b, err)
	require.Equal(b, disk, storage.IsDisk())
	b.Cleanup(func() { _ = storage.Close() })
	return storage
}

func BenchmarkJSONRoutingFields(b *testing.B) {
	previous := common.GetDiskCacheConfig()
	b.Cleanup(func() { common.SetDiskCacheConfig(previous) })

	for _, disk := range []bool{false, true} {
		storageName := "memory"
		if disk {
			storageName = "file"
		}
		b.Run(storageName, func(b *testing.B) {
			common.SetDiskCacheConfig(common.DiskCacheConfig{
				Enabled:     disk,
				ThresholdMB: 0,
				MaxSizeMB:   256,
				Path:        b.TempDir(),
			})
			for _, tc := range benchmarkJSONBodies() {
				if disk && len(tc.body) < 512<<10 {
					// Small bodies are never routed to disk in production;
					// keep disk runs on the payloads that actually hit it.
					continue
				}
				storage := newBenchmarkStorage(b, tc.body, disk)
				b.Run(tc.name, func(b *testing.B) {
					b.SetBytes(int64(len(tc.body)))
					b.ReportAllocs()

					b.Run("old", func(b *testing.B) {
						for b.Loop() {
							model, group, err := legacyParseJSONRoutingFields(storage)
							if err != nil || model == "" {
								b.Fatalf("legacy parse failed: %v", err)
							}
							_ = group
						}
					})
					b.Run("new", func(b *testing.B) {
						for b.Loop() {
							model, group, err := newParseJSONRoutingFields(storage)
							if err != nil || model == "" {
								b.Fatalf("scan parse failed: %v", err)
							}
							_ = group
						}
					})
				})
			}
		})
	}
}

func BenchmarkJSONRoutingFieldsParallel(b *testing.B) {
	previous := common.GetDiskCacheConfig()
	b.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	common.SetDiskCacheConfig(common.DiskCacheConfig{
		Enabled:     false,
		ThresholdMB: 10,
		MaxSizeMB:   1024,
		Path:        b.TempDir(),
	})
	for _, tc := range benchmarkJSONBodies() {
		if tc.name != "small-chat" && tc.name != "image-1mb" {
			continue
		}
		storage := newBenchmarkStorage(b, tc.body, false)
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(tc.body)))
			b.Run("old", func(b *testing.B) {
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						if _, _, err := legacyParseJSONRoutingFields(storage); err != nil {
							b.Fatalf("legacy parse failed: %v", err)
						}
					}
				})
			})
			b.Run("new", func(b *testing.B) {
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						if _, _, err := newParseJSONRoutingFields(storage); err != nil {
							b.Fatalf("scan parse failed: %v", err)
						}
					}
				})
			})
		})
	}
}
