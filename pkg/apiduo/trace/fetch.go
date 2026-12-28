package trace

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Console read path: the log page's trace drawer asks the gateway for one
// trace, and the gateway asks Langfuse. The browser never sees the secret key.
//
// This file is deliberately separate from the exporter: exporting is
// fire-and-forget and drops on pressure, reading is a synchronous user-facing
// request that must answer or fail fast.

// ErrTraceDisabled means the deployment has no working export target, so there
// is nothing to read either. Callers surface this as "not configured", not 500.
var ErrTraceDisabled = errors.New("trace export is disabled")

// ErrObservationNotFound is returned when the trace exists in the log row but
// never reached Langfuse (dropped queue, sampling side, retention).
var ErrObservationNotFound = errors.New("observation not found")

// Observation is the whitelisted slice of a Langfuse observation the console
// renders.
//
// The raw response carries 40+ fields — pricing tiers, internal model ids, the
// flattened OTel attribute dump. None of that belongs in a log drawer, and some
// of it (channel routing attributes) the log page already shows in a shape the
// operator understands. So we map explicitly instead of passing the payload
// through: a Langfuse field rename then breaks compilation here, not the UI.
type Observation struct {
	// ObservationID is the Langfuse span id. The trace id alone opens
	// the trace list page; this is what makes the peek URL land on the exact
	// span, which is where the prompt/answer actually live.
	ObservationID string `json:"observation_id"`
	TraceID       string `json:"trace_id"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	Level         string `json:"level"`
	StatusMessage string `json:"status_message"`
	StartTime     string `json:"start_time"`
	EndTime       string `json:"end_time"`

	// Seconds. Both are zero when Langfuse has no value (non-stream requests
	// have no TTFT; a still-running span has no end).
	LatencySec float64 `json:"latency_s"`
	TtftSec    float64 `json:"ttft_s"`

	Model        string `json:"model"`
	Input        string `json:"input"`
	Output       string `json:"output"`
	PromptTokens int64  `json:"prompt_tokens"`
	OutputTokens int64  `json:"completion_tokens"`

	Environment string `json:"environment"`
	Release     string `json:"release"`

	// ContentSampled is false when metadata sampling kept the span but content
	// sampling stripped input/output. The drawer must say so explicitly —
	// an empty prompt otherwise reads as a capture bug.
	ContentSampled bool   `json:"content_sampled"`
	ContentFlag    string `json:"content_flag"` // sampled, stripped, or unknown for older spans.

	// The dimensions ops filters on. Empty when the span predates the
	// langfuse.trace.metadata.* mapping.
	RequestID string `json:"request_id"`
	ChannelID string `json:"channel_id"`
	Group     string `json:"group"`
	TokenName string `json:"token_name"`
	Format    string `json:"format"`
}

// rawObservation mirrors only the JSON keys we read. Pointers distinguish
// "absent" from "zero" for the numeric fields, because a 0-second TTFT and a
// missing TTFT mean different things to the UI.
type rawObservation struct {
	ID               string          `json:"id"`
	TraceID          string          `json:"traceId"`
	Type             string          `json:"type"`
	Name             string          `json:"name"`
	Level            string          `json:"level"`
	StatusMessage    string          `json:"statusMessage"`
	StartTime        string          `json:"startTime"`
	EndTime          string          `json:"endTime"`
	Latency          *float64        `json:"latency"`
	TimeToFirstToken *float64        `json:"timeToFirstToken"`
	Model            string          `json:"model"`
	Input            json.RawMessage `json:"input"`
	Output           json.RawMessage `json:"output"`
	InputUsage       int64           `json:"inputUsage"`
	OutputUsage      int64           `json:"outputUsage"`
	Environment      string          `json:"environment"`
	Release          string          `json:"release"`
	Metadata         map[string]any  `json:"metadata"`
	IsRoot           bool            `json:"isRootObservation"`
	ParentID         *string         `json:"parentObservationId"`
}

// observationFields is the minimum field set that still carries input, output,
// usage, model and metadata. Without it the v2 list endpoint returns a summary
// row only (the same fields the table shows), which is useless for a detail
// view. Order matters to Langfuse's parser, not to us.
const (
	observationFields     = "basic,io,usage,metadata,model,time,trace_context"
	observationMetaFields = "basic,usage,metadata,model,time,trace_context"
	// metadata must ride along with io: the content_sampled flag lives there,
	// and without it a cold /io read (cache disabled, no request_id, or io
	// answering before meta) would classify an explicitly stripped span as
	// "unknown" and return its body.
	observationIOFields = "basic,io,metadata"
)

// FetchObservation returns the span that represents one request when only its
// trace id is known. Prefer FetchObservationForRequest whenever the log row's
// request_id is available: a shared trace (one traceparent reused across a
// whole agent conversation) has many spans, and only the request_id selects
// the one the operator clicked.
func FetchObservation(traceID string) (*Observation, error) {
	return FetchObservationForRequest(traceID, "")
}

// FetchObservationForRequest returns the span for one request.
//
// Langfuse v4 removed the single-observation endpoint (GET
// /api/public/v2/observations/{id} → 404, "not available in events_only mode"),
// so the only way in is the list endpoint. With requestID we push a
// metadata filter (langfuse.trace.metadata.request_id) to Langfuse so the
// page contains one row instead of the latest twenty full payloads of a
// conversation trace; without it we fall back to traceId only and pick the
// root (or earliest) row locally.
//
// The page is streamed, not buffered. It can hold up to twenty full payloads
// and we want exactly one, and "full" means up to the capture budget per
// body — a two-image trace is several megabytes. Reading the page into memory
// behind a fixed 4 MB limit made that trace fail as a JSON parse error while
// the row we wanted sat complete in the first few hundred kilobytes.
func FetchObservationForRequest(traceID, requestID string) (*Observation, error) {
	return fetchObservation(traceID, requestID, observationFields, current().FetchTimeout())
}

func FetchObservationMeta(traceID, requestID string) (*Observation, error) {
	return fetchObservation(traceID, requestID, observationMetaFields, current().FetchTimeout())
}

func FetchObservationIO(traceID, requestID string) (*Observation, error) {
	return fetchObservation(traceID, requestID, observationIOFields, current().IOTimeout())
}

func fetchObservation(traceID, requestID, fields string, timeout time.Duration) (*Observation, error) {
	conf := currentConf.Load()
	if !conf.Enabled || conf.Host == "" || conf.PublicKey == "" || conf.SecretKey == "" {
		return nil, ErrTraceDisabled
	}

	var key string
	if requestID != "" && conf.LocalCacheLimit() > 0 {
		key = observationKey(traceID, requestID)
		var cached *Observation
		switch fields {
		case observationMetaFields:
			cached = conf.cache.getMeta(key)
		case observationIOFields:
			cached = conf.cache.getBody(key)
		default:
			cached = conf.cache.getFull(key)
		}
		if cached != nil {
			return cached, nil
		}
	}

	endpoint := strings.TrimSuffix(conf.Host, "/") + "/api/public/v2/observations"
	q := url.Values{}
	q.Set("traceId", traceID)
	q.Set("fields", fields)
	if requestID != "" {
		filter, err := requestIDFilter(requestID)
		if err != nil {
			return nil, err
		}
		q.Set("filter", filter)
		// The filter is exact on metadata.request_id, so one row is the
		// expected answer. Keep a small margin rather than 1 for duplicate
		// ingestion retries, and far below the trace-only 20-row page.
		q.Set("limit", "5")
	} else {
		q.Set("limit", "20")
	}

	req, err := http.NewRequest(http.MethodGet, endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	auth := base64.StdEncoding.EncodeToString([]byte(conf.PublicKey + ":" + conf.SecretKey))
	req.Header.Set("Authorization", "Basic "+auth)
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("langfuse unreachable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		// A wrong key is a deployment problem, not a missing trace. Say so
		// loudly enough that it is not mistaken for "sampling dropped it".
		return nil, fmt.Errorf("langfuse rejected credentials: HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("langfuse HTTP %d", resp.StatusCode)
	}

	// No byte ceiling here on purpose. The previous io.ReadAll(LimitReader)
	// had to cap memory because it materialized the whole page; streaming
	// decodes one observation at a time, so the peak is one row — and a row is
	// already bounded by the capture budget. Wall clock is bounded by
	// the per-read timeout instead.
	row, err := decodeRootObservation(resp.Body)
	if errors.Is(err, ErrObservationNotFound) {
		return nil, ErrObservationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("langfuse response: %w", err)
	}

	if fields == observationMetaFields {
		row.Input, row.Output = nil, nil
	}
	obs := mapObservation(row)
	if key != "" {
		switch fields {
		case observationMetaFields:
			obs = conf.cache.putMeta(key, obs)
		case observationIOFields:
			obs = conf.cache.putBody(key, obs)
		default:
			obs = conf.cache.putFull(key, obs)
		}
	}
	return obs, nil
}

// requestIDFilter builds the Langfuse v2 observations metadata filter that
// selects one request's span. The filter is a JSON array of
// {column, key, type, operator, value}; metadata columns require the
// "stringObject" type (plain "string" is rejected with HTTP 400).
//
// Encoding through json.Marshal keeps a request id containing quotes or
// backslashes from breaking out of the query value; the controller validates
// the charset first, so this is defence in depth rather than the only guard.
func requestIDFilter(requestID string) (string, error) {
	filter, err := json.Marshal([]map[string]string{{
		"column":   "metadata",
		"key":      "request_id",
		"type":     "stringObject",
		"operator": "=",
		"value":    requestID,
	}})
	if err != nil {
		return "", err
	}
	return string(filter), nil
}

// decodeRootObservation walks the list response one observation at a time and
// returns the row that represents the request: the one Langfuse flags as root,
// or — when no row carries the flag (older or backfilled data) — the earliest
// start. Rows after the chosen one are never decoded, so a page of twenty large
// payloads costs one payload, not twenty.
//
// Field order is not part of the contract: `meta` may precede `data`, and an
// unknown key is skipped rather than treated as an error.
func decodeRootObservation(r io.Reader) (rawObservation, error) {
	dec := json.NewDecoder(r)
	if err := expectDelim(dec, '{'); err != nil {
		return rawObservation{}, err
	}

	var earliest rawObservation
	var haveEarliest bool

	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return rawObservation{}, err
		}
		if name, _ := key.(string); name != "data" {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return rawObservation{}, err
			}
			continue
		}

		if err := expectDelim(dec, '['); err != nil {
			return rawObservation{}, err
		}
		for dec.More() {
			var row rawObservation
			if err := dec.Decode(&row); err != nil {
				return rawObservation{}, err
			}
			if row.IsRoot {
				return row, nil
			}
			if !haveEarliest || startsBefore(row, earliest) {
				earliest, haveEarliest = row, true
			}
		}
		if err := expectDelim(dec, ']'); err != nil {
			return rawObservation{}, err
		}
	}

	if !haveEarliest {
		return rawObservation{}, ErrObservationNotFound
	}
	return earliest, nil
}

// startsBefore compares two spans by start time. Langfuse returns the page in
// startTime DESC order, so "the first row" is the latest span, not the
// earliest — the fallback below has to compare instead of trusting position.
func startsBefore(a, b rawObservation) bool {
	ta, errA := time.Parse(time.RFC3339Nano, a.StartTime)
	tb, errB := time.Parse(time.RFC3339Nano, b.StartTime)
	if errA == nil && errB == nil {
		return ta.Before(tb)
	}
	// A malformed timestamp leaves text order as the only signal; it is still
	// deterministic, which is what the caller needs.
	return a.StartTime < b.StartTime
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != want {
		return fmt.Errorf("expected %q, got %v", want, tok)
	}
	return nil
}

func mapObservation(row rawObservation) *Observation {
	obs := &Observation{
		ObservationID: row.ID,
		TraceID:       row.TraceID,
		Name:          row.Name,
		Type:          row.Type,
		Level:         row.Level,
		StatusMessage: row.StatusMessage,
		StartTime:     row.StartTime,
		EndTime:       row.EndTime,
		Model:         row.Model,
		PromptTokens:  row.InputUsage,
		OutputTokens:  row.OutputUsage,
		Environment:   row.Environment,
		Release:       row.Release,
	}
	if row.Latency != nil {
		obs.LatencySec = *row.Latency
	}
	if row.TimeToFirstToken != nil {
		obs.TtftSec = *row.TimeToFirstToken
	}

	// langfuse.trace.metadata.* lands at the first level of `metadata`
	// (filterable), while bare attributes are nested under `attributes.`.
	meta := row.Metadata
	obs.RequestID = metaString(meta, "request_id")
	obs.ChannelID = metaString(meta, "channel_id")
	obs.Group = metaString(meta, "group")
	obs.TokenName = metaString(meta, "token_name")
	obs.Format = metaString(meta, "format")

	// Content sampling is a tri-state: true, false, or absent (span written by
	// a build before the flag existed). Absence falls back to "did we get any
	// text", which is the only signal available then.
	sampled, explicit := metaBool(meta, "attributes.apiduo.content_sampled")
	if explicit {
		obs.ContentFlag = contentFlag(sampled)
		obs.ContentSampled = sampled
		if !sampled {
			return obs
		}
	}
	obs.Input, obs.Output = rawToText(row.Input), rawToText(row.Output)
	if !explicit {
		obs.ContentFlag = "unknown"
		obs.ContentSampled = obs.Input != "" || obs.Output != ""
	}

	return obs
}

func contentFlag(sampled bool) string {
	if sampled {
		return "sampled"
	}
	return "stripped"
}

// Keep structured JSON intact, including numbers that would lose precision as float64.
func rawToText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] != '"' {
		return string(raw)
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return ""
	}
	return text
}

// metaString reads one metadata key as text. Langfuse stores our numeric
// dimensions as strings already (they went out as stringValue), but older rows
// or a differently-typed export may hold numbers.
func metaString(meta map[string]any, key string) string {
	v, ok := meta[key]
	if !ok {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	default:
		return ""
	}
}

// metaBool reads one metadata key as a flag, reporting whether it was present
// at all — "absent" and "false" drive different UI copy.
func metaBool(meta map[string]any, key string) (value bool, present bool) {
	v, ok := meta[key]
	if !ok {
		return false, false
	}
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		if x == "true" || x == "1" {
			return true, true
		}
		if x == "false" || x == "0" {
			return false, true
		}
	}
	return false, false
}
