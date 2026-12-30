package modeldetector

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServerReadOnlyRoutes(t *testing.T) {
	server, err := NewServer(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/api/challenges", "/api/banks", "/api/bank?bank_id=gpt"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d: %s", path, response.Code, response.Body.String())
		}
	}
	request := httptest.NewRequest(http.MethodPost, "/api/analyze", strings.NewReader(`{"outputs":[]}`))
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("empty analysis returned %d: %s", response.Code, response.Body.String())
	}
}
