package httpx

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// WriteJSON marshals data and writes it as an application/json response with
// the given status. It marshals before committing the status, so an encode
// failure still yields a well-formed 500 envelope.
func WriteJSON(w http.ResponseWriter, status int, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		slog.Error("encode json response", "err", err)
		body, _ = json.Marshal(errorResponse{
			Error: errorDetail{
				Code: CodeInternal, Message: msgInternal,
			},
		})
		status = errorStatus[CodeInternal]
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(body); err != nil {
		slog.Error("write json response", "err", err)
	}
}

// WriteNoContent writes a bare 204 response.
func WriteNoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}
