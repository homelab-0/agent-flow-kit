// Package strictjson checks JSON protocol envelopes before typed decoding.
package strictjson

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

// Valid checks a single value with unambiguous, case-insensitive ASCII
// field names. Repeated error or type fields must not override earlier ones.
func Valid(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if !uniqueFields(dec, 0) {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

func uniqueFields(dec *json.Decoder, depth int) bool {
	if depth > 32 {
		return false
	}
	start, err := dec.Token()
	if err != nil {
		return false
	}
	if start != json.Delim('{') && start != json.Delim('[') {
		return true
	}
	seen := make(map[string]bool)
	for dec.More() {
		if start == json.Delim('{') {
			token, err := dec.Token()
			key, ok := token.(string)
			// Only ASCII protocol keys. Unicode case folding can otherwise
			// give the decoder aliases such as long s in remote_host.
			if err != nil || !ok || len(key) != utf8.RuneCountInString(key) {
				return false
			}
			key = strings.ToLower(key)
			if seen[key] {
				return false
			}
			seen[key] = true
		}
		if !uniqueFields(dec, depth+1) {
			return false
		}
	}
	_, err = dec.Token()
	return err == nil
}
