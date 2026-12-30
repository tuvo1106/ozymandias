package httpserve

import (
	"encoding/json"
	"net/http"

	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// WriteJSON answers with v. It marshals before it writes the status line, which cannot be taken
// back: a value that does not marshal is a 500 and an error, and not a 200 with no body.
func WriteJSON(w http.ResponseWriter, code int, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		// Not http.Error, which would set text/plain.
		body, code = []byte(`{"status":"error","error":"the response could not be encoded"}`),
			http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(append(body, '\n'))
	return err
}

// WriteError answers with the wire protocol's error body.
func WriteError(w http.ResponseWriter, code int, msg string) {
	_ = WriteJSON(w, code, wire.ErrorResponse{Status: "error", Error: msg})
}
