package domain

import "net/http"

// ErrorCode is the stable, client-facing error identifier (design §18.3).
// Clients must branch on the code, never on the Chinese message.
type ErrorCode string

const (
	CodeInvalidPath           ErrorCode = "invalid_path"
	CodeInvalidRequest        ErrorCode = "invalid_request"
	CodeUnsafeArchive         ErrorCode = "unsafe_archive"
	CodeUnauthorized          ErrorCode = "unauthorized"
	CodeForbidden             ErrorCode = "forbidden"
	CodeCSRFFailed            ErrorCode = "csrf_failed"
	CodeNotFound              ErrorCode = "not_found"
	CodePathConflict          ErrorCode = "path_conflict"
	CodeOverwriteRequired     ErrorCode = "overwrite_required"
	CodeRevisionConflict      ErrorCode = "revision_conflict"
	CodeUploadExpired         ErrorCode = "upload_expired"
	CodeUploadTooLarge        ErrorCode = "upload_too_large"
	CodeExpandedLimitExceeded ErrorCode = "expanded_limit_exceeded"
	CodeEntryRequired         ErrorCode = "entry_required"
	CodeInvalidEntry          ErrorCode = "invalid_entry"
	CodeNoHTML                ErrorCode = "no_html"
	CodeRateLimited           ErrorCode = "rate_limited"
	CodeUploadQuotaExceeded   ErrorCode = "upload_quota_exceeded"
	CodeStorageUnavailable    ErrorCode = "storage_unavailable"
	CodeServerBusy            ErrorCode = "server_busy"
	CodeInternal              ErrorCode = "internal_error"
)

var httpStatus = map[ErrorCode]int{
	CodeInvalidPath:           http.StatusBadRequest,
	CodeInvalidRequest:        http.StatusBadRequest,
	CodeUnsafeArchive:         http.StatusBadRequest,
	CodeUnauthorized:          http.StatusUnauthorized,
	CodeForbidden:             http.StatusForbidden,
	CodeCSRFFailed:            http.StatusForbidden,
	CodeNotFound:              http.StatusNotFound,
	CodePathConflict:          http.StatusConflict,
	CodeOverwriteRequired:     http.StatusConflict,
	CodeRevisionConflict:      http.StatusConflict,
	CodeUploadExpired:         http.StatusGone,
	CodeUploadTooLarge:        http.StatusRequestEntityTooLarge,
	CodeExpandedLimitExceeded: http.StatusRequestEntityTooLarge,
	CodeEntryRequired:         http.StatusUnprocessableEntity,
	CodeInvalidEntry:          http.StatusUnprocessableEntity,
	CodeNoHTML:                http.StatusUnprocessableEntity,
	CodeRateLimited:           http.StatusTooManyRequests,
	CodeUploadQuotaExceeded:   http.StatusTooManyRequests,
	CodeStorageUnavailable:    http.StatusServiceUnavailable,
	CodeServerBusy:            http.StatusServiceUnavailable,
	CodeInternal:              http.StatusInternalServerError,
}

// HTTPStatus maps a code to its HTTP status; unknown codes are 500.
func (c ErrorCode) HTTPStatus() int {
	if s, ok := httpStatus[c]; ok {
		return s
	}
	return http.StatusInternalServerError
}

// Candidate is an entry-page choice for a multi-HTML upload.
type Candidate struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}

// AppError is a business error carrying a stable code and a user-facing message.
type AppError struct {
	Code       ErrorCode
	Message    string
	Status     PathStatus
	Path       string
	Candidates []Candidate
	Err        error
}

func (e *AppError) Error() string {
	if e.Err != nil {
		return string(e.Code) + ": " + e.Message + ": " + e.Err.Error()
	}
	return string(e.Code) + ": " + e.Message
}

func (e *AppError) Unwrap() error { return e.Err }

// E builds an AppError with a code and message.
func E(code ErrorCode, msg string) *AppError { return &AppError{Code: code, Message: msg} }
