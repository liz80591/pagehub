package httpview

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestViewHandlerNeverSetsCookie(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/a/", nil)
	req.AddCookie(&http.Cookie{Name: "pagehub_session", Value: "x"})
	New().ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Set-Cookie") != "" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(rec.Code, rec.Header())
	}
}

func TestViewHandlerRejectsWrites(t *testing.T) {
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		rec := httptest.NewRecorder()
		New().ServeHTTP(rec, httptest.NewRequest(m, "/", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", m, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	New().ServeHTTP(rec, httptest.NewRequest("HEAD", "/", nil))
	if rec.Code != 200 {
		t.Fatal("HEAD", rec.Code)
	}
}
