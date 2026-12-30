package httpserve

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteJSON_AValueThatDoesNotEncodeIsA500(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := WriteJSON(rec, http.StatusOK, make(chan int)); err == nil {
		t.Error("no error for a value that cannot be encoded")
	}
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("answered %d %q, want a JSON 500", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestWriteError_AnswersTheWireErrorBody(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, http.StatusTeapot, `no "tea"`)
	if got, want := rec.Body.String(), `{"status":"error","error":"no \"tea\""}`+"\n"; rec.Code != http.StatusTeapot || got != want {
		t.Errorf("answered %d %s, want 418 %s", rec.Code, got, want)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("an answer may be cached")
	}
}
