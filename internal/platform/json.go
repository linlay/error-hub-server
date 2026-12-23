// Package platform contains shared telemetry validation and audit logic.
package platform

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

var ErrInvalidJSON = errors.New("invalid JSON object")

// Go's struct decoder accepts duplicate and case-insensitive keys. Check each
// object's keys exactly, including escaped duplicates, before decoding values.
func ExactObject(data []byte, fields string, dst any) error {
	if !utf8.Valid(data) {
		return ErrInvalidJSON
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return ErrInvalidJSON
	}
	allowed := strings.Fields(fields)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		i := slices.Index(allowed, name)
		if err != nil || !ok || i < 0 {
			return ErrInvalidJSON
		}
		allowed = slices.Delete(allowed, i, i+1)
		var value json.RawMessage
		if dec.Decode(&value) != nil || string(value) == "null" {
			return ErrInvalidJSON
		}
	}
	if _, err := dec.Token(); err != nil {
		return ErrInvalidJSON
	}
	if _, err := dec.Token(); err != io.EOF || json.Unmarshal(data, dst) != nil {
		return ErrInvalidJSON
	}
	return nil
}
