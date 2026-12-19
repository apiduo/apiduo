package common

import (
	"errors"
	"io"

	"github.com/MoeForge/moego/json"
)

// DecodeJsonStrict decodes a single JSON value and rejects unknown struct fields.
func DecodeJsonStrict(reader io.Reader, v any) error {
	dec := json.NewDecoder(reader)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra struct{}
	if err := dec.Decode(&extra); err != io.EOF {
		if err != nil {
			return err
		}
		return errors.New("multiple JSON values in request body")
	}
	return nil
}
