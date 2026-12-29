package toolpacks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const maxText = 100 << 10 // bytes of file text returned to a model

// Runner executes pack tools against the real service APIs using the stored
// credential. Base URLs are fields so tests can point them at a stub.
type Runner struct {
	Store         *Store
	Client        *http.Client
	GitHubAPI     string
	DriveAPI      string
	NotionAPI     string
	SlackAPI      string
	LinearAPI     string
	GitLabAPI     string
	SentryAPI     string
	TavilyAPI     string
	WebClient     *http.Client // public addresses only; see web.go
	AppAPIURL     string
	InternalToken string
}

func NewRunner(store *Store) *Runner {
	return &Runner{
		Store:         store,
		Client:        &http.Client{Timeout: 20 * time.Second},
		GitHubAPI:     serviceURL("GITHUB_API_URL", "https://api.github.com"),
		DriveAPI:      "https://www.googleapis.com/drive/v3",
		NotionAPI:     "https://api.notion.com/v1",
		SlackAPI:      "https://slack.com/api",
		LinearAPI:     "https://api.linear.app/graphql",
		GitLabAPI:     serviceURL("GITLAB_URL", "https://gitlab.com") + "/api/v4",
		SentryAPI:     serviceURL("SENTRY_URL", "https://sentry.io") + "/api/0",
		TavilyAPI:     "https://api.tavily.com",
		WebClient:     publicClient(),
		AppAPIURL:     os.Getenv("NMC3_APP_API_URL"),
		InternalToken: internalToken(),
	}
}

// ServiceURLs are the settings that point a pack at a self-hosted service. The
// tools server runs apart from this process, so they are passed on to it.
var ServiceURLs = []string{"GITHUB_API_URL", "GITLAB_URL", "SENTRY_URL"}

// serviceURL reads one of ServiceURLs.
func serviceURL(key, fallback string) string {
	if v := strings.TrimRight(os.Getenv(key), "/"); v != "" {
		return v
	}
	return fallback
}

func internalToken() string {
	if path := os.Getenv("NMC3_INTERNAL_TOKEN_FILE"); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return os.Getenv("NMC3_INTERNAL_TOKEN")
}

// ErrNotConnected is returned when a pack has no credential.
type ErrNotConnected struct{ Pack string }

func (e ErrNotConnected) Error() string {
	return fmt.Sprintf("%s is not connected. Connect it from the Tools page in the console, then retry.", e.Pack)
}

// Call runs one tool. The result is JSON-serializable and never contains the
// credential.
func (r *Runner) Call(ctx context.Context, packID, tool string, args json.RawMessage) (any, error) {
	pack, ok := Find(packID)
	if !ok {
		return nil, fmt.Errorf("unknown tool pack %q", packID)
	}
	known := false
	for _, t := range pack.Tools {
		known = known || t.Name == tool
	}
	if !known {
		return nil, fmt.Errorf("unknown tool %s.%s", packID, tool)
	}
	var in map[string]any
	if len(args) > 0 {
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, errors.New("arguments must be a JSON object")
		}
	}
	a := arguments(in)
	switch packID {
	case "repo":
		return r.repository(ctx, tool, a)
	case "web":
		return r.readPage(ctx, a)
	}
	cred, err := r.credential(ctx, packID)
	if err != nil {
		return nil, err
	}
	switch packID {
	case "github":
		return r.github(ctx, cred, tool, a)
	case "notion":
		return r.notion(ctx, cred, tool, a)
	case "slack":
		return r.slack(ctx, cred, tool, a)
	case "linear":
		return r.linear(ctx, cred.AccessToken, tool, a)
	case "gitlab":
		return r.gitlab(ctx, cred.AccessToken, tool, a)
	case "sentry":
		return r.sentry(ctx, cred.AccessToken, tool, a)
	case "tavily":
		return r.tavily(ctx, cred.AccessToken, a)
	}
	return r.drive(ctx, cred, tool, a)
}

func (r *Runner) account(ctx context.Context, pack, token string) (string, error) {
	switch pack {
	case "github":
		return r.GitHubLogin(ctx, token)
	case "gdrive":
		return r.DriveAccount(ctx, token)
	case "notion":
		return r.NotionAccount(ctx, token)
	case "slack":
		return r.SlackAccount(ctx, token)
	case "linear":
		return r.linearAccount(ctx, token)
	case "gitlab":
		return r.gitlabAccount(ctx, token)
	case "sentry":
		return r.sentryAccount(ctx, token)
	case "tavily":
		return r.tavilyAccount(ctx, token)
	default:
		return "", fmt.Errorf("unknown account provider")
	}
}

func (r *Runner) credential(ctx context.Context, pack string) (Credential, error) {
	cred, ok := r.Store.Get(pack)
	if !ok {
		return Credential{}, ErrNotConnected{pack}
	}
	if cred.Kind == "oauth" && !cred.Expiry.IsZero() && time.Until(cred.Expiry) < time.Minute {
		provider, _ := ProviderFor(pack)
		next, err := provider.Refresh(ctx, r.Client, cred)
		if err != nil {
			return Credential{}, err
		}
		if err := r.Store.Put(pack, next); err != nil {
			return Credential{}, err
		}
		return next, nil
	}
	return cred, nil
}

type arguments map[string]any

func (a arguments) str(key string) string {
	s, _ := a[key].(string)
	return strings.TrimSpace(s)
}

func (a arguments) limit() int {
	n, _ := a["limit"].(float64)
	switch {
	case n < 1:
		return 10
	case n > 30:
		return 30
	}
	return int(n)
}

func (a arguments) number(key string) int {
	n, _ := a[key].(float64)
	return int(n)
}

func (a arguments) require(keys ...string) error {
	for _, k := range keys {
		if a[k] == nil || a[k] == "" {
			return fmt.Errorf("%s is required", k)
		}
	}
	return nil
}

// getJSON performs an authenticated GET. Error text is derived from the
// status only, so an upstream body can never echo a credential into a result.
func (r *Runner) getJSON(ctx context.Context, rawURL, token string, headers map[string]string, out any) error {
	body, err := r.get(ctx, rawURL, token, headers)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}

func (r *Runner) get(ctx context.Context, rawURL, token string, headers map[string]string) ([]byte, error) {
	return r.request(ctx, http.MethodGet, rawURL, "Bearer "+token, headers, nil)
}

// postJSON sends a JSON body with a bearer token and decodes the answer.
func (r *Runner) postJSON(ctx context.Context, rawURL, token string, headers map[string]string, in, out any) error {
	body, err := r.request(ctx, http.MethodPost, rawURL, "Bearer "+token, headers, in)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}

func (r *Runner) request(ctx context.Context, method, rawURL, authorization string, headers map[string]string, in any) ([]byte, error) {
	var payload io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", authorization)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return nil, errors.New("the service could not be reached")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, errors.New("the service response could not be read")
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, errors.New("the connection was rejected (401). Reconnect it from the Tools page")
	case resp.StatusCode == http.StatusForbidden:
		return nil, errors.New("access denied (403): the connected account lacks permission or is rate limited")
	case resp.StatusCode == http.StatusNotFound:
		return nil, errors.New("not found (404)")
	case resp.StatusCode >= 400:
		return nil, fmt.Errorf("the service returned status %d", resp.StatusCode)
	}
	return body, nil
}

func truncate(s string) (string, bool) {
	if len(s) <= maxText {
		return s, false
	}
	cut := maxText
	for cut > 0 && s[cut]&0xC0 == 0x80 { // do not split a UTF-8 rune
		cut--
	}
	return s[:cut], true
}

func esc(s string) string { return url.PathEscape(s) }
