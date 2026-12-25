package result

import (
	"encoding/json"
	"testing"
)

func TestImageUsageWireRoundTrip(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"total_tokens":0}`, `{"total_tokens":0}`},
		{`{"input_tokens":0,"output_tokens":2,"private":"hidden"}`, `{"input_tokens":0,"output_tokens":2}`},
		{`{"input_tokens_details":{"image_tokens":0,"cached_tokens":0,"cached_tokens_details":{"text_tokens":0,"private":1}}}`, `{"input_tokens_details":{"cached_tokens":0,"cached_tokens_details":{"text_tokens":0},"image_tokens":0}}`},
		{`{"output_tokens_details":{"text_tokens":"bad"},"total_tokens":3}`, `{"total_tokens":3}`},
		{`{"total_tokens":12,"input_tokens_details":{"image_tokens":7,"cached_tokens_details":{"image_tokens":-1}}}`, `{"input_tokens_details":{"image_tokens":7},"total_tokens":12}`},
	} {
		usage := ParseImageUsage([]byte(tc.raw))
		for range 2 {
			wire, err := json.Marshal(usage)
			if err != nil || string(wire) != tc.want {
				t.Fatalf("unexpected counters, want %s", tc.want)
			}
			var decoded ImageUsage
			if err := json.Unmarshal(wire, &decoded); err != nil {
				t.Fatal(err)
			}
			usage = &decoded
		}
	}
	for _, raw := range []string{``, `null`, `[]`, `false`, `{}`, `{"private":1}`, `{"total_tokens":null,"input_tokens":8}`, `{"input_tokens":0,"output_tokens":-1}`, `{"input_tokens":1.5}`, `{"total_tokens":9223372036854775808}`, `{"input_tokens":"2"}`, `{"input_tokens_details":{"private":1}}`} {
		if ParseImageUsage([]byte(raw)) != nil {
			t.Errorf("untrustworthy usage accepted for %s", raw)
		}
	}
}
