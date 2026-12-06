package openai

import (
	"encoding/json"
	"net/http"
)

// WriteJSON writes v as a JSON response with the given status code.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError writes an error response in the OpenAI format, e.g.
// {"error": {"message": "...", "type": "invalid_request_error"}}.
func WriteError(w http.ResponseWriter, status int, typ, msg string) {
	WriteJSON(w, status, ErrorResponse{Error: ErrorDetail{Message: msg, Type: typ}})
}
