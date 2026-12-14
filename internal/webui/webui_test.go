package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerServesAgentDocs(t *testing.T) {
	h := Handler()
	for _, tc := range []struct {
		path        string
		contentType string
		contains    string
	}{
		{path: "/docs/openapi.yaml", contentType: "application/yaml", contains: "openapi: 3.0.3"},
		{path: "/docs/agent-skill.md", contentType: "text/markdown", contains: "# OmniReview review task skill"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			r := httptest.NewRequest("GET", tc.path, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
			}
			if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, tc.contentType) {
				t.Fatalf("Content-Type = %q", got)
			}
			if !strings.Contains(w.Body.String(), tc.contains) {
				t.Fatalf("response does not contain %q", tc.contains)
			}
		})
	}
}
