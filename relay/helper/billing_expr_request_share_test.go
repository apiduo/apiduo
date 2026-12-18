package helper

import (
	"sync"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The frozen body is read-only: every re-resolve (compact repricing, tier
// fallbacks) reuses the same slice instead of copying the whole request body.
// Headers are still an independent copy so rewriting one request's header
// cannot leak into another.
func TestCloneRequestInputSharesReadOnlyBody(t *testing.T) {
	src := billingexpr.RequestInput{
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    []byte(`{"model":"shared","service_tier":"fast"}`),
	}
	clone := cloneRequestInput(src)
	require.Equal(t, src.Body, clone.Body)
	require.NotEmpty(t, clone.Body)
	assert.Same(t, &src.Body[0], &clone.Body[0], "Body must share the read-only backing array")

	clone.Headers["X-Test"] = "1"
	assert.NotContains(t, src.Headers, "X-Test", "clone headers must be independent")
	src.Headers["Content-Type"] = "text/plain"
	assert.Equal(t, "application/json", clone.Headers["Content-Type"])
}

// Concurrent clones share the body bytes; reading them through ojson in
// parallel must stay race-free (run with -race).
func TestCloneRequestInputSharedBodyConcurrentReads(t *testing.T) {
	src := billingexpr.RequestInput{
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    []byte(`{"model":"shared","service_tier":"fast","n":1}`),
	}
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				clone := cloneRequestInput(src)
				assert.Equal(t, "shared", ojson.GetBytes(clone.Body, "model").String())
				assert.Equal(t, "application/json", clone.Headers["Content-Type"])
			}
		}()
	}
	wg.Wait()
}
