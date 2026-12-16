package httpadmin

import (
	"encoding/json"
	"errors"
	"net/http"

	"pagehub/internal/domain"
)

type apiError struct {
	status     int
	Code       string             `json:"error"`
	Message    string             `json:"message"`
	Status     domain.PathStatus  `json:"status,omitempty"`
	Path       string             `json:"path,omitempty"`
	Candidates []domain.Candidate `json:"candidates,omitempty"`
	RequestID  string             `json:"request_id"`
}

func apiErr(status int, code, msg string) apiError {
	return apiError{status: status, Code: code, Message: msg}
}

// errorInfo maps an error to HTTP status, code and a safe message. Internal
// errors never leak SQL, paths or stack traces.
func errorInfo(err error) (int, string, string) {
	var ae *domain.AppError
	if errors.As(err, &ae) {
		if ae.Code == domain.CodeInternal {
			return 500, string(ae.Code), "伺服器內部錯誤。"
		}
		return ae.Code.HTTPStatus(), string(ae.Code), ae.Message
	}
	return 500, string(domain.CodeInternal), "伺服器內部錯誤。"
}

func toAPIError(err error) apiError {
	status, code, msg := errorInfo(err)
	e := apiErr(status, code, msg)
	var ae *domain.AppError
	if errors.As(err, &ae) && ae.Code != domain.CodeInternal {
		e.Status, e.Path, e.Candidates = ae.Status, ae.Path, ae.Candidates
	}
	return e
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	enc.Encode(v)
}

func writeJSONError(w http.ResponseWriter, r *http.Request, e apiError) {
	e.RequestID = reqID(r)
	writeJSON(w, e.status, e)
}

func (s *server) logErr(r *http.Request, err error) {
	var ae *domain.AppError
	if !errors.As(err, &ae) || ae.Code == domain.CodeInternal {
		s.Logger.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err, "request_id", reqID(r))
	}
}
