package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/khangdoan514/hacktx-2026/internal/platform"
)

func TestGuardRefusesACallThatNamesNobody(t *testing.T) {
	t.Setenv("NMC3_INTERNAL_TOKEN", "secret")
	h := guardInternal(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, tc := range []struct {
		headers map[string]string
		want    int
	}{
		{map[string]string{}, 401},
		{map[string]string{platform.UserHeader: "ada"}, 401},
		{map[string]string{platform.InternalHeader: "secret"}, 401},
		{map[string]string{platform.InternalHeader: "secret", platform.UserHeader: "ada"}, 204},
		{map[string]string{platform.InternalHeader: "secret", platform.WorkerHeader: "1"}, 204},
	} {
		req := httptest.NewRequest("GET", "/v1/agent-runs", nil)
		for k, v := range tc.headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%v: %d, want %d", tc.headers, rec.Code, tc.want)
		}
	}
}
