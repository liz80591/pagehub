package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPathCheckJSONNullables(t *testing.T) {
	b, _ := json.Marshal(PathCheck{Path: "em/x", Status: PathFree, URL: "http://h:8765/em/x/", Message: "可用"})
	want := `{"path":"em/x","status":"free","owner":null,"url":"http://h:8765/em/x/","revision":null,"message":"可用"}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
	rev := int64(3)
	b, _ = json.Marshal(PathCheck{Path: "em/x", Status: PathMine, Owner: &Owner{ID: 7, DisplayName: "小王"}, Revision: &rev})
	want = `{"path":"em/x","status":"mine","owner":{"id":7,"display_name":"小王"},"url":"","revision":3,"message":""}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}

func TestPublishResultJSON(t *testing.T) {
	b, _ := json.Marshal(PublishResult{Path: "em/q4", URL: "u", Title: "Q4", Entry: "index.html", Result: ResultOverwritten, Revision: 4})
	want := `{"path":"em/q4","url":"u","title":"Q4","entry":"index.html","result":"overwritten","revision":4}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}

func TestUploadAnalysisJSON(t *testing.T) {
	a := UploadAnalysis{UploadID: "u1", ExpiresAt: time.Date(2026, 12, 16, 7, 0, 0, 0, time.FixedZone("TPE", 8*3600)),
		SizeBytes: 10, FileCount: 2, Candidates: []Candidate{{Path: "a.html", Title: "A"}}}
	b, _ := json.Marshal(a)
	want := `{"upload_id":"u1","expires_at":"2026-12-15T23:00:00Z","size_bytes":10,"file_count":2,"ignored_count":0,"stripped_prefix":"","big5_converted_count":0,"candidates":[{"path":"a.html","title":"A"}],"selected_entry":"","title":""}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
	b, _ = json.Marshal(UploadAnalysis{})
	var m map[string]any
	json.Unmarshal(b, &m)
	if c, ok := m["candidates"].([]any); !ok || len(c) != 0 {
		t.Fatalf("candidates must encode as [] not null: %s", b)
	}
}
