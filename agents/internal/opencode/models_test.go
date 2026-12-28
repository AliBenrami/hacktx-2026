package opencode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestModelsPutTheDefaultFirst(t *testing.T) {
	t.Setenv("NMC3_DEMO_MODEL_URL", "")
	modelRetry = time.Millisecond
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/model" || r.URL.Query().Get("location[directory]") != "/work" {
			t.Errorf("request %s", r.URL)
		}
		if calls++; calls == 1 {
			_, _ = w.Write([]byte(`{"data":[]}`)) // still loading
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"b","providerID":"p","name":"Bee","enabled":true,"capabilities":{"tools":true}},
			{"id":"a","providerID":"p","name":"Ant","enabled":true},
			{"id":"off","providerID":"p","name":"Off","enabled":false}]}`))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fallback string
		want     []string
	}{
		{"p/b", []string{"p/b", "p/a"}},
		{"gone/model", []string{"gone/model", "p/a", "p/b"}},
	} {
		c := &Coordinator{client: client, workdir: "/work", defaultModel: tc.fallback}
		got, err := c.Models(context.Background())
		if err != nil || got.Default != tc.fallback || len(got.Models) != len(tc.want) {
			t.Fatalf("%+v %v", got, err)
		}
		for i, id := range tc.want {
			if got.Models[i].ID != id {
				t.Errorf("%s: model %d = %s, want %s", tc.fallback, i, got.Models[i].ID, id)
			}
		}
	}
}
