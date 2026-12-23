package loki

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func FuzzParseNanoAndResponse(f *testing.F) {
	for _, seed := range []string{
		`0`, `-1`, `-1000000000`, `9223372036854775807`, `-9223372036854775808`,
		`1710000000000000000`, `1.5`, `1710000000.5`, `+42`, ` 42 `, `0x10`, `1e3`,
		`9223372036854775808`, `not-a-number`,
		`{"status":"success","data":{"resultType":"streams","result":[]}}`,
		`{"status":"success","data":{"result":null}}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 64*1024 {
			t.Skip()
		}
		// A Loki timestamp is a decimal integer number of nanoseconds. A
		// decimal fraction, hexadecimal value, exponent, or overflow is not.
		text := string(raw)
		want, parseErr := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		got, ok := parseNano(text)
		if parseErr != nil {
			if ok {
				t.Fatalf("parseNano(%q) accepted a value outside the decimal integer range: %s", text, got)
			}
		} else {
			if !ok {
				t.Fatalf("parseNano(%q) rejected a decimal integer", text)
			}
			wantTime := time.Unix(0, want).UTC()
			if !got.Equal(wantTime) {
				t.Fatalf("parseNano(%q) = %s, want %s", text, got, wantTime)
			}
		}
		var response lokiResponse
		_ = json.Unmarshal(raw, &response)
	})
}
