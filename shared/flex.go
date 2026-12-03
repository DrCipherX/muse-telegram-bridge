package shared

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// FlexInt64 decodes a JSON number — integer or float — or a numeric
// string as int64. Python's json.dump writes some timestamps as
// floats (1796106600.0); a strict int64 field rejects the whole
// file, so every timestamp/id field decoded from a file Python may
// have written goes through this type. Floats truncate toward zero,
// like int(f) in Python.
type FlexInt64 int64

// UnmarshalJSON implements json.Unmarshaler.
func (f *FlexInt64) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err == nil {
		if i, err := n.Int64(); err == nil {
			*f = FlexInt64(i)
			return nil
		}
		if fl, err := n.Float64(); err == nil {
			*f = FlexInt64(fl)
			return nil
		}
	}
	var str string
	if err := json.Unmarshal(b, &str); err == nil {
		str = strings.TrimSpace(str)
		if i, err := strconv.ParseInt(str, 10, 64); err == nil {
			*f = FlexInt64(i)
			return nil
		}
		if fl, err := strconv.ParseFloat(str, 64); err == nil {
			*f = FlexInt64(fl)
			return nil
		}
	}
	return fmt.Errorf("shared: not a number: %s", s)
}
