package domain

import (
	"encoding/json"
	"time"
)

// Shared service/HTTP contract types (design §18.1, §18.3). Web and API
// handlers encode these directly; their JSON shape is part of the API.

// Owner identifies a page owner in check results.
type Owner struct {
	ID          int64  `json:"id"`
	DisplayName string `json:"display_name"`
}

// PathCheck is the result of CheckPath. Owner and Revision are null when no
// page exists at the path.
type PathCheck struct {
	Path     string     `json:"path"`
	Status   PathStatus `json:"status"`
	Owner    *Owner     `json:"owner"`
	URL      string     `json:"url"`
	Revision *int64     `json:"revision"`
	Message  string     `json:"message"`
}

// PublishOutcome says whether a publish created or overwrote a page.
type PublishOutcome string

const (
	ResultCreated     PublishOutcome = "created"
	ResultOverwritten PublishOutcome = "overwritten"
)

// PublishResult is returned by Publish (HTTP 201 created / 200 overwritten).
type PublishResult struct {
	Path     string         `json:"path"`
	URL      string         `json:"url"`
	Title    string         `json:"title"`
	Entry    string         `json:"entry"`
	Result   PublishOutcome `json:"result"`
	Revision int64          `json:"revision"`
}

// UploadAnalysis describes prepared (not yet published) content.
// ExpiresAt is encoded as RFC3339 UTC.
type UploadAnalysis struct {
	UploadID           string      `json:"upload_id"`
	ExpiresAt          time.Time   `json:"expires_at"`
	SizeBytes          int64       `json:"size_bytes"`
	FileCount          int         `json:"file_count"`
	IgnoredCount       int         `json:"ignored_count"`
	StrippedPrefix     string      `json:"stripped_prefix"`
	Big5ConvertedCount int         `json:"big5_converted_count"`
	Candidates         []Candidate `json:"candidates"`
	SelectedEntry      string      `json:"selected_entry"`
	Title              string      `json:"title"`
}

// MarshalJSON normalizes ExpiresAt to UTC and Candidates to [] when empty.
func (a UploadAnalysis) MarshalJSON() ([]byte, error) {
	type plain UploadAnalysis
	p := plain(a)
	p.ExpiresAt = p.ExpiresAt.UTC().Truncate(time.Second)
	if p.Candidates == nil {
		p.Candidates = []Candidate{}
	}
	return json.Marshal(p)
}
