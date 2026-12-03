package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAPIAndSwaggerUIEndpoints(t *testing.T) {
	handler, _, _, _ := setupTestAPI(t, 100, 100)

	// 1. GET /openapi.yaml returns embedded spec containing all M3 paths and ErrorEnvelope.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.yaml", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /openapi.yaml status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/yaml") {
		t.Errorf("Content-Type = %q, want application/yaml", ct)
	}
	spec := rec.Body.String()
	requiredTokens := []string{
		"openapi: 3.0.3",
		"/buildings:",
		"/rooms:",
		"/rooms/find-available:",
		"/rooms/{code}:",
		"/rooms/{code}/schedule:",
		"/rooms/{code}/alternatives:",
		"/health:",
		"/admin/closures:",
		"/admin/closures/{id}:",
		"/admin/overrides:",
		"/admin/overrides/{id}:",
		"ErrorEnvelope:",
		"ApiKeyAuth:",
	}
	for _, token := range requiredTokens {
		if !strings.Contains(spec, token) {
			t.Errorf("openapi.yaml missing required token %q", token)
		}
	}

	// 2. GET /docs returns Swagger UI HTML referencing /openapi.yaml.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/docs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /docs status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), "/openapi.yaml") {
		t.Error("Swagger UI HTML does not reference /openapi.yaml")
	}
}
