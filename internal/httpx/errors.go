package httpx

import (
	"context"
	"log/slog"
	"net/http"
)

type ErrorCode string

const (
	CodeBadRequest      ErrorCode = "bad_request"
	CodeUnauthorized    ErrorCode = "unauthorized"
	CodeNotFound        ErrorCode = "not_found"
	CodeTooLarge        ErrorCode = "too_large"
	CodeTooManyRequests ErrorCode = "too_many_requests"
	CodeInternal        ErrorCode = "internal"
)

const msgInternal = "something went wrong"

type APIError struct {
	Code    ErrorCode
	Message string
}

func (e *APIError) Error() string {
	return string(e.Code) + ": " + e.Message
}

var errorStatus = map[ErrorCode]int{
	CodeBadRequest:      http.StatusBadRequest,            // 400
	CodeUnauthorized:    http.StatusUnauthorized,          // 401
	CodeNotFound:        http.StatusNotFound,              // 404
	CodeTooLarge:        http.StatusRequestEntityTooLarge, // 413
	CodeTooManyRequests: http.StatusTooManyRequests,       // 429
	CodeInternal:        http.StatusInternalServerError,   // 500
}

type errorDetail struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

type errorResponse struct {
	Error errorDetail `json:"error"`
}

// WriteError renders an APIError as the single `{"error":{"code","message"}}`
// envelope, choosing the HTTP status from the error code. It lives here so
// other packages (for example internal/auth) can emit the same error shape.
func WriteError(w http.ResponseWriter, e *APIError) {
	if e == nil {
		slog.Error("WriteError called with nil error")
		e = internalError()
	}

	status, ok := errorStatus[e.Code]
	if !ok {
		// Code with no status mapped for it
		slog.Error("no status mapped for error code", "code", e.Code)
		e = internalError()
		status = errorStatus[CodeInternal]
	}

	WriteJSON(w, status, errorResponse{
		Error: errorDetail{
			Code: e.Code, Message: e.Message,
		},
	})
}

func BadRequest(msg string) *APIError {
	return &APIError{Code: CodeBadRequest, Message: msg}
}

func Unauthorized(msg string) *APIError {
	return &APIError{Code: CodeUnauthorized, Message: msg}
}

func NotFound(msg string) *APIError {
	return &APIError{Code: CodeNotFound, Message: msg}
}

func TooLarge(msg string) *APIError {
	return &APIError{Code: CodeTooLarge, Message: msg}
}

func TooManyRequests(msg string) *APIError {
	return &APIError{Code: CodeTooManyRequests, Message: msg}
}

func internalError() *APIError {
	return &APIError{Code: CodeInternal, Message: msgInternal}
}

func Internal(ctx context.Context, err error) *APIError {
	slog.Error("internal error", "err", err, "request_id", GetRequestId(ctx))
	return internalError()
}

func NotFoundHandler(w http.ResponseWriter, r *http.Request) {
	WriteError(w, NotFound("resource not found"))
}
