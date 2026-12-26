package result

// ImageUsage mirrors token counters only. Never echo arbitrary upstream metadata.
type ImageUsage struct {
	zeros         reportedZeros
	InputTokens   int64         `json:"input_tokens"`
	OutputTokens  int64         `json:"output_tokens"`
	TotalTokens   int64         `json:"total_tokens"`
	InputDetails  *TokenDetails `json:"input_tokens_details,omitempty"`
	OutputDetails *TokenDetails `json:"output_tokens_details,omitempty"`
}
type TokenDetails struct {
	zeros         reportedZeros
	TextTokens    int64         `json:"text_tokens"`
	ImageTokens   int64         `json:"image_tokens"`
	CachedTokens  int64         `json:"cached_tokens,omitempty"`
	CachedDetails *CachedTokens `json:"cached_tokens_details,omitempty"`
}
type CachedTokens struct {
	zeros       reportedZeros
	TextTokens  int64 `json:"text_tokens"`
	ImageTokens int64 `json:"image_tokens"`
}

type ImageResult struct {
	Usage  *ImageUsage `json:"usage,omitempty"`
	Index  int         `json:"index"`
	Status string      `json:"status,omitempty"`
	Path   string      `json:"path,omitempty"`
	URI    string      `json:"uri,omitempty"`
	Error  string      `json:"error,omitempty"`
}

type Result struct {
	OK        bool          `json:"ok"`
	JobID     string        `json:"job_id,omitempty"`
	Prompt    string        `json:"prompt,omitempty"`
	Status    string        `json:"status,omitempty"`
	Count     int           `json:"count,omitempty"`
	Completed int           `json:"completed,omitempty"`
	Failed    int           `json:"failed,omitempty"`
	Images    []ImageResult `json:"images,omitempty"`
	Error     string        `json:"error,omitempty"`
	RawOutput string        `json:"raw_output,omitempty"`
}
