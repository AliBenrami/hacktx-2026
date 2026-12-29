package toolpacks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// connectors serves canned provider answers and records what was sent.
func connectors(t *testing.T) (*Runner, *[]string) {
	t.Helper()
	sent := &[]string{}
	routes := map[string]string{
		"GET /repos/o/r/pulls/7":                                 `{"number":7,"title":"Fix","state":"open","changed_files":3,"head":{"ref":"fix","sha":"abc"},"base":{"ref":"main"},"user":{"login":"a"},"html_url":"u"}`,
		"GET /repos/o/r/pulls/7/files":                           `[{"filename":"a.go","status":"modified","patch":"@@ +1 @@"},{"filename":"b.bin","status":"added"},{"filename":"big.go","status":"added","patch":"` + strings.Repeat("x", 70<<10) + `"}]`,
		"GET /repos/o/r/commits/HEAD/check-runs":                 `{"total_count":1,"check_runs":[{"name":"ci","status":"completed","conclusion":"failure","html_url":"c"}]}`,
		"GET /repos/o/r/commits":                                 `[{"sha":"abc","html_url":"c","commit":{"message":"m","author":{"name":"a","date":"d"}}}]`,
		"POST /repos/o/r/issues":                                 `{"number":9,"html_url":"https://x/9"}`,
		"POST /repos/o/r/issues/9/comments":                      `{"html_url":"https://x/9#c"}`,
		"GET /gitlab/user":                                       `{"username":"tanuki"}`,
		"GET /gitlab/projects/g%2Fp/merge_requests/3":            `{"iid":3,"title":"MR","state":"opened","web_url":"w","source_branch":"s","target_branch":"main","author":{"username":"a"}}`,
		"GET /gitlab/projects/g%2Fp/merge_requests/3/diffs":      `[{"new_path":"a.go","diff":"@@","new_file":true}]`,
		"GET /gitlab/projects/g%2Fp/merge_requests":              `[{"iid":3,"title":"MR","state":"opened","web_url":"w","author":{"username":"a"}}]`,
		"GET /gitlab/projects/g%2Fp/repository/files/dir%2Fa.go": `{"file_path":"dir/a.go","size":3,"content":"YWJj"}`,
		"GET /sentry/organizations/":                             `[{"slug":"acme","name":"Acme"}]`,
		"GET /sentry/organizations/acme/issues/":                 `[{"id":"5","shortId":"WEB-5","title":"Boom","count":"12","userCount":3,"permalink":"p","project":{"slug":"web"}}]`,
		"GET /sentry/organizations/acme/issues/5/events/latest/": `{"eventID":"e","title":"Boom","user":{"email":"person@example.com"},"tags":[{"key":"release","value":"1"},{"key":"user","value":"email:person@example.com"}],"entries":[{"type":"exception","data":{"values":[{"type":"TypeError","value":"x is null","stacktrace":{"frames":[{"function":"main","filename":"m.js","lineNo":1},{"function":"fail","filename":"f.js","lineNo":9,"inApp":true}]}}]}}]}`,
		"GET /tavily/usage":                                      `{"account":{"current_plan":"Researcher"}}`,
		"POST /tavily/search":                                    `{"results":[{"title":"T","url":"https://e.com","content":"C","score":0.9}]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/linear" {
			*sent = append(*sent, r.Header.Get("Authorization")+" "+string(body))
			switch q := string(body); {
			case strings.Contains(q, "searchIssues"):
				fmt.Fprint(w, `{"data":{"searchIssues":{"nodes":[{"identifier":"ENG-1","title":"Bug","url":"l","state":{"name":"Todo"},"assignee":null,"team":{"key":"ENG"}}]}}}`)
			case strings.Contains(q, "teams(filter") && strings.Contains(q, "ENG"):
				fmt.Fprint(w, `{"data":{"teams":{"nodes":[{"id":"team-id"}]}}}`)
			case strings.Contains(q, "teams(filter"):
				fmt.Fprint(w, `{"data":{"teams":{"nodes":[]}}}`)
			case strings.Contains(q, "issueCreate"):
				fmt.Fprint(w, `{"data":{"issueCreate":{"success":true,"issue":{"identifier":"ENG-2","title":"T","url":"l2"}}}}`)
			case strings.Contains(q, "viewer"):
				fmt.Fprint(w, `{"data":{"viewer":{"email":"a@b.c","organization":{"name":"Acme"}}}}`)
			default:
				fmt.Fprint(w, `{"errors":[{"message":"Entity not found: Issue"}]}`)
			}
			return
		}
		*sent = append(*sent, r.Method+" "+r.URL.EscapedPath()+" "+r.Header.Get("Authorization")+" "+string(body))
		if out, ok := routes[r.Method+" "+r.URL.EscapedPath()]; ok {
			fmt.Fprint(w, out)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	r := NewRunner(NewStore(t.TempDir()))
	r.GitHubAPI, r.GitLabAPI, r.SentryAPI, r.TavilyAPI, r.LinearAPI = srv.URL, srv.URL+"/gitlab", srv.URL+"/sentry", srv.URL+"/tavily", srv.URL+"/linear"
	for _, pack := range []string{"github", "gitlab", "sentry", "tavily", "linear"} {
		if err := r.Store.Put(pack, Credential{Kind: "token", AccessToken: pack + "-key"}); err != nil {
			t.Fatal(err)
		}
	}
	return r, sent
}

func TestConnectorTools(t *testing.T) {
	r, sent := connectors(t)
	for _, tc := range []struct{ pack, tool, args, want, request string }{
		{"github", "get_pull_request", `{"owner":"o","repo":"r","number":7}`, `"patch":"@@ +1 @@"`, "Bearer github-key"},
		{"github", "list_checks", `{"owner":"o","repo":"r"}`, `"conclusion":"failure"`, ""},
		{"github", "list_commits", `{"owner":"o","repo":"r"}`, `"message":"m"`, ""},
		{"github", "create_issue", `{"owner":"o","repo":"r","title":"T","body":"B"}`, `"number":9`, `{"body":"B","title":"T"}`},
		{"github", "add_comment", `{"owner":"o","repo":"r","number":9,"body":"B"}`, `"created":true`, `{"body":"B"}`},
		{"gitlab", "get_merge_request", `{"project":"g/p","number":3}`, `"status":"added"`, "Bearer gitlab-key"},
		{"gitlab", "list_merge_requests", `{"project":"g/p"}`, `"merge_requests":[`, ""},
		{"gitlab", "get_file", `{"project":"g/p","path":"dir/a.go"}`, `"content":"abc"`, ""},
		{"sentry", "search_issues", `{"organization":"acme"}`, `"short_id":"WEB-5"`, "Bearer sentry-key"},
		{"sentry", "get_latest_event", `{"organization":"acme","issue_id":"5"}`, `"frames":["f.js:9 in fail (your code)","m.js:1 in main"]`, ""},
		{"tavily", "search", `{"query":"q"}`, `"url":"https://e.com"`, `"query":"q"`},
		{"linear", "search_issues", `{"query":"bug"}`, `"issue":"ENG-1"`, "linear-key {"},
		{"linear", "create_issue", `{"team":"ENG","title":"T","body":"B"}`, `"issue":"ENG-2"`, `"teamId":"team-id"`},
	} {
		*sent = nil
		out, err := call(t, r, tc.pack, tc.tool, tc.args)
		if err != nil {
			t.Errorf("%s.%s: %v", tc.pack, tc.tool, err)
			continue
		}
		b, _ := json.Marshal(out)
		if !strings.Contains(string(b), tc.want) {
			t.Errorf("%s.%s = %.400s, want %s", tc.pack, tc.tool, b, tc.want)
		}
		if !strings.Contains(strings.Join(*sent, "\n"), tc.request) {
			t.Errorf("%s.%s sent %v, want %s", tc.pack, tc.tool, *sent, tc.request)
		}
	}
	// Oversized files are listed, not dropped, and nobody's address leaks.
	pr, _ := call(t, r, "github", "get_pull_request", `{"owner":"o","repo":"r","number":7}`)
	if pr["truncated"] != true || len(pr["files"].([]any)) != 3 || pr["files"].([]any)[2].(map[string]any)["note"] == nil {
		t.Fatalf("pull request %v", pr)
	}
	event, _ := call(t, r, "sentry", "get_latest_event", `{"organization":"acme","issue_id":"5"}`)
	if strings.Contains(fmt.Sprint(event), "person@example.com") {
		t.Fatalf("personal data in %v", event)
	}
	if _, err := call(t, r, "linear", "create_issue", `{"team":"NOPE","title":"T","body":"B"}`); err == nil || !strings.Contains(err.Error(), "list_teams") {
		t.Fatalf("unknown team: %v", err)
	}
	if _, err := call(t, r, "linear", "get_issue", `{"issue":"ENG-404"}`); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("linear error: %v", err)
	}
}

func TestTokensAreCheckedWithTheirOwnService(t *testing.T) {
	r, _ := connectors(t)
	for pack, want := range map[string]string{"gitlab": "tanuki", "sentry": "Acme", "tavily": "Tavily Researcher", "linear": "a@b.c (Acme)"} {
		got, err := r.account(context.Background(), pack, "key")
		if err != nil || got != want {
			t.Errorf("%s account %q %v, want %q", pack, got, err, want)
		}
	}
}

func TestReadPage(t *testing.T) {
	r, _ := stub(t)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/image" {
			w.Header().Set("Content-Type", "image/png")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><head><title>Hi &amp; bye</title><style>p{}</style><script>steal()</script></head><body><nav>Menu</nav><h1>Head</h1><p>One <b>two</b></p></body></html>`)
	}))
	defer page.Close()
	// The real client must refuse this address: it is on the loopback network.
	for _, address := range []string{page.URL, "http://localhost:1/", "http://169.254.169.254/latest/meta-data", "http://[::1]/"} {
		if _, err := call(t, r, "web", "read_page", `{"url":"`+address+`"}`); err == nil || !strings.Contains(err.Error(), "public internet") {
			t.Errorf("%s was not refused: %v", address, err)
		}
	}
	// Some resolvers read a bare number as 127.0.0.1 and others do not know it.
	for _, address := range []string{"http://2130706433/", "file:///etc/passwd", "ftp://e.com", "example.com", "http://user:pw@e.com"} {
		if _, err := call(t, r, "web", "read_page", `{"url":"`+address+`"}`); err == nil {
			t.Errorf("%s was accepted", address)
		}
	}
	r.WebClient = page.Client()
	got, err := call(t, r, "web", "read_page", `{"url":"`+page.URL+`"}`)
	if err != nil || got["title"] != "Hi & bye" || got["content"] != "Head\nOne two" {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := call(t, r, "web", "read_page", `{"url":"`+page.URL+`/image"}`); err == nil {
		t.Fatal("an image was read as text")
	}
}

func TestPublicAddress(t *testing.T) {
	for ip, want := range map[string]bool{
		"93.184.216.34": true, "2606:2800:220:1::1": true,
		"10.0.0.1": false, "127.0.0.1": false, "169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false,
		"::1": false, "::ffff:10.0.0.1": false, "fd00::1": false, "fe80::1": false, "64:ff9b::a00:1": false, "2002:a00:1::": false,
	} {
		if got := publicAddress(netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s public=%v", ip, got)
		}
	}
}
