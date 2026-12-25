package result

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

// Keep the existing numeric Go fields. On the wire, an explicit zero is
// evidence, while a missing counter says nothing about the charge.
type reportedZeros map[string]bool

type counters map[string]int64

// A map unmarshal would silently accept the last copy of a counter.
// Keep only recognized fields and reject conflicting copies of those keys.
func usageFields(raw []byte, allowed ...string) map[string]json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		key, err := decoder.Token()
		var value json.RawMessage
		if err != nil || decoder.Decode(&value) != nil {
			return nil
		}
		name, ok := key.(string)
		if !ok || !slices.Contains(allowed, name) {
			continue
		}
		if _, seen := fields[name]; seen {
			return nil
		}
		fields[name] = value
	}
	return fields
}

func readCounters(fields map[string]json.RawMessage, dst map[string]*int64) (reportedZeros, error) {
	var zeros reportedZeros
	for key, value := range dst {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		if string(raw) == "null" || json.Unmarshal(raw, value) != nil || *value < 0 {
			return nil, errors.New("invalid image usage counter")
		}
		if *value == 0 {
			if zeros == nil {
				zeros = make(reportedZeros)
			}
			zeros[key] = true
		}
	}
	return zeros, nil
}

func (zeros reportedZeros) fields(counts counters) map[string]any {
	out := make(map[string]any)
	for name, value := range counts {
		if value > 0 || (value == 0 && zeros[name]) {
			out[name] = value
		}
	}
	return out
}

func (u ImageUsage) MarshalJSON() ([]byte, error) {
	out := u.zeros.fields(counters{"input_tokens": u.InputTokens, "output_tokens": u.OutputTokens, "total_tokens": u.TotalTokens})
	for key, details := range map[string]*TokenDetails{"input_tokens_details": u.InputDetails, "output_tokens_details": u.OutputDetails} {
		if details == nil {
			continue
		}
		block := details.zeros.fields(counters{"text_tokens": details.TextTokens, "image_tokens": details.ImageTokens, "cached_tokens": details.CachedTokens})
		if c := details.CachedDetails; c != nil {
			cached := c.zeros.fields(counters{"text_tokens": c.TextTokens, "image_tokens": c.ImageTokens})
			if len(cached) != 0 {
				block["cached_tokens_details"] = cached
			}
		}
		if len(block) != 0 {
			out[key] = block
		}
	}
	return json.Marshal(out)
}

func (u *ImageUsage) UnmarshalJSON(data []byte) error {
	fields := usageFields(data, "input_tokens", "output_tokens", "total_tokens", "input_tokens_details", "output_tokens_details")
	if fields == nil {
		return errors.New("invalid image usage")
	}
	var v ImageUsage
	zeros, err := readCounters(fields, map[string]*int64{"input_tokens": &v.InputTokens, "output_tokens": &v.OutputTokens, "total_tokens": &v.TotalTokens})
	if err != nil {
		return err
	}
	v.zeros = zeros
	v.InputDetails = readDetails(fields["input_tokens_details"])
	v.OutputDetails = readDetails(fields["output_tokens_details"])
	*u = v
	return nil
}

// A bad detail block cannot invalidate an otherwise trustworthy total.
func readDetails(data json.RawMessage) *TokenDetails {
	fields := usageFields(data, "image_tokens", "text_tokens", "cached_tokens", "cached_tokens_details")
	if fields == nil {
		return nil
	}
	var v TokenDetails
	zeros, err := readCounters(fields, map[string]*int64{"image_tokens": &v.ImageTokens, "text_tokens": &v.TextTokens, "cached_tokens": &v.CachedTokens})
	if err != nil {
		return nil
	}
	v.zeros = zeros
	if nested := usageFields(fields["cached_tokens_details"], "text_tokens", "image_tokens"); nested != nil {
		var c CachedTokens
		if z, err := readCounters(nested, map[string]*int64{"text_tokens": &c.TextTokens, "image_tokens": &c.ImageTokens}); err == nil && (len(z) > 0 || c.TextTokens > 0 || c.ImageTokens > 0) {
			c.zeros = z
			v.CachedDetails = &c
		}
	}
	if len(v.zeros) == 0 && v.TextTokens == 0 && v.ImageTokens == 0 && v.CachedTokens == 0 && v.CachedDetails == nil {
		return nil
	}
	return &v
}

// ParseImageUsage is best effort. A valid image remains deliverable even
// when its accounting data must be reconciled separately.
func ParseImageUsage(raw []byte) *ImageUsage {
	var u ImageUsage
	if len(raw) == 0 || json.Unmarshal(raw, &u) != nil {
		return nil
	}
	if len(u.zeros) == 0 && u.InputTokens == 0 && u.OutputTokens == 0 && u.TotalTokens == 0 && u.InputDetails == nil && u.OutputDetails == nil {
		return nil
	}
	return &u
}
