package domain

import (
	"errors"
	"fmt"
	"testing"
)

func TestErrorCodeHTTPStatus(t *testing.T) {
	cases := map[ErrorCode]int{
		CodeInvalidPath: 400, CodeInvalidRequest: 400, CodeUnsafeArchive: 400,
		CodeUnauthorized: 401, CodeForbidden: 403, CodeCSRFFailed: 403,
		CodeNotFound: 404, CodePathConflict: 409, CodeOverwriteRequired: 409,
		CodeRevisionConflict: 409, CodeUploadExpired: 410, CodeUploadTooLarge: 413,
		CodeExpandedLimitExceeded: 413, CodeEntryRequired: 422, CodeInvalidEntry: 422,
		CodeNoHTML: 422, CodeRateLimited: 429, CodeUploadQuotaExceeded: 429,
		CodeStorageUnavailable: 503, CodeServerBusy: 503, CodeInternal: 500,
	}
	for code, want := range cases {
		if got := code.HTTPStatus(); got != want {
			t.Errorf("%s: got %d want %d", code, got, want)
		}
	}
	if got := ErrorCode("nope").HTTPStatus(); got != 500 {
		t.Errorf("unknown code: got %d", got)
	}
}

func TestAppErrorUnwrap(t *testing.T) {
	base := errors.New("disk")
	e := &AppError{Code: CodeStorageUnavailable, Message: "空間不足", Err: base}
	if !errors.Is(e, base) {
		t.Fatal("Unwrap must expose Err")
	}
	var ae *AppError
	if !errors.As(fmt.Errorf("wrap: %w", e), &ae) || ae.Code != CodeStorageUnavailable {
		t.Fatal("As failed")
	}
	if e.Error() == "" {
		t.Fatal("Error() must not be empty")
	}
}

func TestEConstructor(t *testing.T) {
	e := E(CodePathConflict, "已被使用")
	if e.Code != CodePathConflict || e.Message != "已被使用" {
		t.Fatalf("%+v", e)
	}
}
