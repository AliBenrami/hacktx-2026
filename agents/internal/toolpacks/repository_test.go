package toolpacks

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A scope covers one branch, so pull requests into another one stay unread.
func TestScopedPullRequestsStayOnTheGrantedBranch(t *testing.T) {
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		switch {
		case strings.HasSuffix(r.URL.Path, "/github-scope"):
			_, _ = w.Write([]byte(`{"token":"t","full_name":"acme/shop","branch":"main"}`))
		case strings.HasSuffix(r.URL.Path, "/pulls"), strings.HasSuffix(r.URL.Path, "/files"):
			_, _ = w.Write([]byte(`[]`))
		case strings.HasSuffix(r.URL.Path, "/pulls/1"):
			_, _ = w.Write([]byte(`{"number":1,"base":{"ref":"main"}}`))
		case strings.HasSuffix(r.URL.Path, "/issues/3"):
			_, _ = w.Write([]byte(`{"number":3,"title":"a real issue"}`))
		case strings.HasSuffix(r.URL.Path, "/issues/2"):
			_, _ = w.Write([]byte(`{"number":2,"title":"secret","pull_request":{}}`))
		default:
			_, _ = w.Write([]byte(`{"number":2,"base":{"ref":"secret"}}`))
		}
	}))
	defer server.Close()
	r, _ := stub(t)
	r.Client, r.GitHubAPI, r.AppAPIURL, r.InternalToken = server.Client(), server.URL, server.URL, "internal"
	scope := `"scope":"0123456789abcdef0123"`
	if _, err := call(t, r, "repo", "get_pull_request", `{`+scope+`,"number":1}`); err != nil {
		t.Fatal(err)
	}
	asked = nil
	if _, err := call(t, r, "repo", "get_pull_request", `{`+scope+`,"number":2,"base":"secret"}`); err == nil {
		t.Fatal("read a pull request into another branch")
	}
	for _, uri := range asked {
		if strings.HasSuffix(uri, "/files?per_page=100") {
			t.Fatal("fetched the diff before checking the branch")
		}
	}
	if _, err := call(t, r, "repo", "get_issue", `{`+scope+`,"number":2}`); err == nil {
		t.Fatal("read a pull request as an issue")
	}
	if _, err := call(t, r, "repo", "get_issue", `{`+scope+`,"number":3}`); err != nil {
		t.Fatal(err)
	}
	asked = nil
	if _, err := call(t, r, "repo", "list_pull_requests", `{`+scope+`}`); err != nil || !strings.Contains(strings.Join(asked, " "), "base=main") {
		t.Fatalf("%v %v", err, asked)
	}
}
