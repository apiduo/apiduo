package middleware

import (
	"errors"
	"fmt"
	"io"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
)

// jsonRoutingFields is what routing reads from a JSON request body: how many
// top-level "model" members there are (duplicates are rejected so every
// parser agrees on the model), and the first top-level "model" / "group"
// values.
type jsonRoutingFields struct {
	modelCount int
	model      jsonRoutingFieldValue
	group      jsonRoutingFieldValue
}

type jsonValueKind uint8

const (
	jsonValueString jsonValueKind = iota + 1
	jsonValueNull
	jsonValueOther
)

// jsonRoutingFieldValue is the first top-level occurrence of one field. raw
// holds the JSON string literal (quotes included) when kind is
// jsonValueString.
type jsonRoutingFieldValue struct {
	exists bool
	kind   jsonValueKind
	raw    []byte
}

// StringValue keeps the rules the ojson-backed lookup had: a missing or null
// field is the empty string, any other non-string value is rejected.
func (v jsonRoutingFieldValue) StringValue(field string) (string, error) {
	if !v.exists || v.kind == jsonValueNull {
		return "", nil
	}
	if v.kind != jsonValueString {
		return "", fmt.Errorf("field %s must be a string", field)
	}
	// Decode with the same ojson unescaper the old GetManyBytes lookup used:
	// common.Unmarshal replaces invalid UTF-8 bytes with U+FFFD and decodes
	// reversed surrogate pairs to two replacement runes, while ojson keeps the
	// raw bytes / collapses the pair. The value is a complete JSON string
	// literal, so the parse always yields a String result.
	result := ojson.ParseBytes(v.raw)
	if result.Type != ojson.String {
		return "", fmt.Errorf("field %s must be a string", field)
	}
	return result.String(), nil
}

type jsonScanMode uint8

const (
	jsonScanRootValue jsonScanMode = iota
	jsonScanTopKeyOrEnd
	jsonScanTopKey
	jsonScanColon
	jsonScanTopValue
	jsonScanValueString
	jsonScanSkipContainer
	jsonScanSkipScalar
	jsonScanAfterValue
	jsonScanDone
)

const (
	jsonKeyOther uint8 = iota
	jsonKeyModel
	jsonKeyGroup
)

// jsonRoutingFieldsScanner collects jsonRoutingFields in a single pass. The
// payload is validated separately (ojson.ValidBytes / ojson.ValidReader), so
// the scanner only follows the structure of valid JSON: it never reports
// syntax errors and simply stops reading once the root object ends.
type jsonRoutingFieldsScanner struct {
	mode jsonScanMode

	keyBuf       [64]byte
	keyLen       int
	keyEscaped   bool
	keyHasEscape bool
	keyKind      uint8

	valueBuf      []byte
	valueEscaped  bool
	captureTarget *jsonRoutingFieldValue

	skipDepth int
	inString  bool
	escaped   bool

	fields jsonRoutingFields
}

func (s *jsonRoutingFieldsScanner) appendKey(c byte) {
	if s.keyLen < len(s.keyBuf) {
		s.keyBuf[s.keyLen] = c
	}
	s.keyLen++
}

func (s *jsonRoutingFieldsScanner) finishKey() {
	s.keyKind = jsonKeyOther
	// A spelling of "model" or "group" takes at most 30 bytes when fully
	// escaped, so a key longer than the buffer cannot be either.
	if s.keyLen > len(s.keyBuf) {
		return
	}
	if !s.keyHasEscape {
		switch string(s.keyBuf[:s.keyLen]) {
		case "model":
			s.keyKind = jsonKeyModel
			s.fields.modelCount++
		case "group":
			s.keyKind = jsonKeyGroup
		}
		return
	}
	raw := make([]byte, 0, s.keyLen+2)
	raw = append(raw, '"')
	raw = append(raw, s.keyBuf[:s.keyLen]...)
	raw = append(raw, '"')
	var name string
	if err := common.Unmarshal(raw, &name); err != nil {
		return
	}
	switch name {
	case "model":
		s.keyKind = jsonKeyModel
		s.fields.modelCount++
	case "group":
		s.keyKind = jsonKeyGroup
	}
}

// recordValue marks the first value seen for the current top-level key and
// returns its backing field so a string value can be captured. Later
// occurrences of the same key are ignored, matching ojson's first-member
// lookup.
func (s *jsonRoutingFieldsScanner) recordValue(kind jsonValueKind) *jsonRoutingFieldValue {
	var target *jsonRoutingFieldValue
	switch s.keyKind {
	case jsonKeyModel:
		target = &s.fields.model
	case jsonKeyGroup:
		target = &s.fields.group
	default:
		return nil
	}
	if target.exists {
		return nil
	}
	target.exists = true
	target.kind = kind
	return target
}

func (s *jsonRoutingFieldsScanner) result() jsonRoutingFields { return s.fields }

func (s *jsonRoutingFieldsScanner) Write(data []byte) (int, error) {
	i := 0
	for i < len(data) {
		switch s.mode {
		case jsonScanRootValue:
			for i < len(data) && isJSONSpaceByte(data[i]) {
				i++
			}
			if i == len(data) {
				return len(data), nil
			}
			if data[i] != '{' {
				// A root that is not an object has none of the routing fields.
				s.mode = jsonScanDone
				return len(data), nil
			}
			i++
			s.mode = jsonScanTopKeyOrEnd

		case jsonScanTopKeyOrEnd:
			for i < len(data) && isJSONSpaceByte(data[i]) {
				i++
			}
			if i == len(data) {
				return len(data), nil
			}
			if data[i] != '"' {
				s.mode = jsonScanDone
				return len(data), nil
			}
			i++
			s.keyLen = 0
			s.keyEscaped = false
			s.keyHasEscape = false
			s.mode = jsonScanTopKey

		case jsonScanTopKey:
			for i < len(data) {
				c := data[i]
				i++
				if s.keyEscaped {
					s.keyEscaped = false
					s.appendKey(c)
					continue
				}
				if c == '\\' {
					s.keyEscaped = true
					s.keyHasEscape = true
					s.appendKey(c)
					continue
				}
				if c == '"' {
					s.finishKey()
					s.mode = jsonScanColon
					break
				}
				s.appendKey(c)
			}

		case jsonScanColon:
			for i < len(data) && isJSONSpaceByte(data[i]) {
				i++
			}
			if i == len(data) {
				return len(data), nil
			}
			if data[i] != ':' {
				s.mode = jsonScanDone
				return len(data), nil
			}
			i++
			s.mode = jsonScanTopValue

		case jsonScanTopValue:
			for i < len(data) && isJSONSpaceByte(data[i]) {
				i++
			}
			if i == len(data) {
				return len(data), nil
			}
			c := data[i]
			i++
			switch c {
			case '"':
				s.captureTarget = s.recordValue(jsonValueString)
				if s.captureTarget != nil {
					s.valueBuf = append(s.valueBuf[:0], '"')
				}
				s.valueEscaped = false
				s.mode = jsonScanValueString
			case '{', '[':
				s.recordValue(jsonValueOther)
				s.skipDepth = 1
				s.inString = false
				s.escaped = false
				s.mode = jsonScanSkipContainer
			case 't', 'f':
				s.recordValue(jsonValueOther)
				s.mode = jsonScanSkipScalar
			case 'n':
				s.recordValue(jsonValueNull)
				s.mode = jsonScanSkipScalar
			default: // number
				s.recordValue(jsonValueOther)
				s.mode = jsonScanSkipScalar
			}

		case jsonScanValueString:
			for i < len(data) {
				if s.valueEscaped {
					s.valueEscaped = false
					if s.captureTarget != nil {
						s.valueBuf = append(s.valueBuf, data[i])
					}
					i++
					continue
				}
				start := i
				for i < len(data) && data[i] != '"' && data[i] != '\\' {
					i++
				}
				if s.captureTarget != nil && i > start {
					s.valueBuf = append(s.valueBuf, data[start:i]...)
				}
				if i == len(data) {
					break
				}
				c := data[i]
				i++
				if s.captureTarget != nil {
					s.valueBuf = append(s.valueBuf, c)
				}
				if c == '\\' {
					s.valueEscaped = true
					continue
				}
				if s.captureTarget != nil {
					s.captureTarget.raw = append([]byte(nil), s.valueBuf...)
					s.captureTarget = nil
				}
				s.mode = jsonScanAfterValue
				break
			}

		case jsonScanSkipContainer:
		container:
			for i < len(data) {
				if s.inString {
					if s.escaped {
						s.escaped = false
						i++
						continue
					}
					for i < len(data) && data[i] != '"' && data[i] != '\\' {
						i++
					}
					if i == len(data) {
						break
					}
					c := data[i]
					i++
					if c == '\\' {
						s.escaped = true
					} else {
						s.inString = false
					}
					continue
				}
				c := data[i]
				i++
				switch c {
				case '"':
					s.inString = true
				case '{', '[':
					s.skipDepth++
				case '}', ']':
					s.skipDepth--
					if s.skipDepth == 0 {
						s.mode = jsonScanAfterValue
						break container
					}
				}
			}

		case jsonScanSkipScalar:
			for i < len(data) {
				c := data[i]
				if c == ',' || c == '}' || c == ']' || isJSONSpaceByte(c) {
					s.mode = jsonScanAfterValue
					break
				}
				i++
			}

		case jsonScanAfterValue:
			for i < len(data) && isJSONSpaceByte(data[i]) {
				i++
			}
			if i == len(data) {
				return len(data), nil
			}
			switch data[i] {
			case ',':
				i++
				s.mode = jsonScanTopKeyOrEnd
			case '}':
				i++
				s.mode = jsonScanDone
			default:
				s.mode = jsonScanDone
				return len(data), nil
			}

		default: // jsonScanDone
			return len(data), nil
		}
	}
	return len(data), nil
}

// scanRequestJSONFields validates the body as JSON and collects its top-level
// routing fields in one pass: disk bodies are read once through ValidReader
// with the scanner on the reader, memory bodies run the SIMD validator and
// then the scanner over the immutable bytes. Both replace the previous
// validate-then-key-count-then-field-lookup sequence.
func scanRequestJSONFields(storage common.BodyStorage) (jsonRoutingFields, error) {
	var scanner jsonRoutingFieldsScanner
	if storage.IsDisk() {
		reader, err := storage.NewReader()
		if err != nil {
			return jsonRoutingFields{}, err
		}
		defer reader.Close()
		valid, err := ojson.ValidReader(io.TeeReader(reader, &scanner))
		if err != nil {
			return jsonRoutingFields{}, err
		}
		if !valid {
			return jsonRoutingFields{}, errors.New("invalid JSON request body")
		}
	} else {
		requestBody, err := storage.Bytes()
		if err != nil {
			return jsonRoutingFields{}, err
		}
		if !ojson.ValidBytes(requestBody) {
			return jsonRoutingFields{}, errors.New("invalid JSON request body")
		}
		_, _ = scanner.Write(requestBody)
	}
	return scanner.result(), nil
}

func isJSONSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}
