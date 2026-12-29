package opencode

// REST client for the local OpenCode service (see
// https://opencode.ai/v2/docs/api). Authentication is HTTP Basic with the
// fixed user "opencode" and the service password from the service
// registration file or OPENCODE_SERVICE_PASSWORD. The password is only ever
// sent in the Authorization header and never logged.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/khangdoan514/hacktx-2026/agents/internal/toolpacks"
)

const serviceUser = "opencode"

// callTimeout bounds ordinary REST calls. Wait blocks server-side until the
// session idles, so it uses the caller's context with no client timeout.
var callTimeout = 30 * time.Second

type Client struct {
	baseURL      string
	password     string
	passwordFile string
	client       *http.Client
}

func defaultServiceFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "opencode", "service.json")
}

// ResolvePassword prefers the environment, then the service registration
// file. It returns an error when neither is configured so the failure is
// explicit at startup instead of a 401 at runtime.
func ResolvePassword() (string, error) {
	if v := os.Getenv("OPENCODE_SERVICE_PASSWORD"); v != "" {
		return v, nil
	}
	path := os.Getenv("OPENCODE_SERVICE_FILE")
	if path == "" {
		path = defaultServiceFile()
	}
	if path == "" {
		return "", fmt.Errorf("OpenCode service password is not configured")
	}
	return readServicePassword(path)
}

func readServicePassword(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read OpenCode service registration: %w", err)
	}
	var registration struct {
		Password string `json:"password"`
	}
	if err := json.Unmarshal(data, &registration); err != nil || registration.Password == "" {
		return "", fmt.Errorf("invalid OpenCode service registration")
	}
	return registration.Password, nil
}

func NewClient(baseURL, password string, client *http.Client) (*Client, error) {
	if baseURL == "" || password == "" {
		return nil, fmt.Errorf("OpenCode URL and service password are required")
	}
	if client == nil {
		client = &http.Client{}
	}
	return &Client{baseURL: baseURL, password: password, passwordFile: os.Getenv("OPENCODE_SERVICE_FILE"), client: client}, nil
}

func (c *Client) call(ctx context.Context, method, path string, body any, out any) error {
	return c.callWithTimeout(ctx, method, path, body, out, callTimeout)
}

func (c *Client) callWithTimeout(ctx context.Context, method, path string, body any, out any, timeout time.Duration) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode OpenCode request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("create OpenCode request: %w", err)
	}
	password := c.password
	if c.passwordFile != "" {
		// The host service can rotate its registration while the agent runs.
		// Read the mounted file for each request so a restart is not required.
		password, err = readServicePassword(c.passwordFile)
		if err != nil {
			return err
		}
	}
	request.SetBasicAuth(serviceUser, password)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.client.Do(request)
	if err != nil {
		return fmt.Errorf("OpenCode request failed: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("read OpenCode response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail := strings.TrimSpace(string(data))
		if len(detail) > 180 {
			detail = detail[:180]
		}
		return fmt.Errorf("OpenCode returned HTTP %d: %s", response.StatusCode, detail)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode OpenCode response: %w", err)
		}
	}
	return nil
}

// Session mirrors the subset of Session.Info the coordinator needs: identity,
// outcome, cost, and token usage.
type Session struct {
	ID    string `json:"id"`
	Model struct {
		ID         string `json:"id"`
		ProviderID string `json:"providerID"`
	} `json:"model"`
	Location struct {
		Directory string `json:"directory"`
	} `json:"location"`
	Outcome string  `json:"outcome"`
	Cost    float64 `json:"cost"`
	Tokens  struct {
		Input     int `json:"input"`
		Output    int `json:"output"`
		Reasoning int `json:"reasoning"`
	} `json:"tokens"`
}

type sessionEnvelope struct {
	Data Session `json:"data"`
}

type messageEnvelope struct {
	Data []Message `json:"data"`
}

// Message mirrors the assistant/user message shape used for event mapping.
// Only text and tool parts are interpreted; other parts are ignored.
type Message struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Text     string         `json:"text,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
	Agent    string         `json:"agent"`
	Content  []Part         `json:"content"`
	Time     Times          `json:"time"`
	Error    *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// Part is one piece of an assistant message.
type Part struct {
	Type  string         `json:"type"`
	Text  string         `json:"text"`
	Name  string         `json:"name"`
	ID    string         `json:"id"`
	State map[string]any `json:"state"`
	Time  Times          `json:"time"`
}

// Times are epoch milliseconds; zero means OpenCode did not report one.
type Times struct {
	Created   int64 `json:"created,omitempty"`
	Completed int64 `json:"completed,omitempty"`
}

func (c *Client) CreateSession(ctx context.Context, directory, title, agent, providerID, modelID string) (Session, error) {
	return c.CreateAgentSession(ctx, directory, title, agent, providerID, modelID, nil)
}

// CreateAgentSession also adds agent profiles that are not in the checked-in
// opencode.jsonc, which is how an agent published from the builder runs.
func (c *Client) CreateAgentSession(ctx context.Context, directory, title, agent, providerID, modelID string, profiles map[string]any) (Session, error) {
	owner := toolpacks.ContextOwner(ctx)
	if owner != "" || len(profiles) > 0 {
		var err error
		directory, err = connectionProject(directory, owner, profiles)
		if err != nil {
			return Session{}, err
		}
	}
	var out sessionEnvelope
	body := map[string]any{
		"location": map[string]string{"directory": directory},
		"title":    title,
	}
	if owner != "" {
		body["metadata"] = map[string]string{"nmc3_owner": owner}
	}
	// The agent id selects the opencode.jsonc profile (instructions and
	// deny-by-default permissions). An empty id leaves OpenCode's default,
	// which this project locks down as well.
	if agent != "" {
		body["agent"] = agent
	}
	if providerID != "" && modelID != "" {
		body["model"] = map[string]string{"providerID": providerID, "id": modelID}
	}
	if err := c.call(ctx, http.MethodPost, "/api/session", body, &out); err != nil {
		return Session{}, err
	}
	if out.Data.ID == "" {
		return Session{}, fmt.Errorf("OpenCode created an empty session")
	}
	return out.Data, nil
}

func (c *Client) Prompt(ctx context.Context, sessionID, text string) error {
	return c.PromptWithFiles(ctx, sessionID, text, nil)
}

// FileAttachment uses OpenCode's native prompt attachment API. The caller
// supplies a data URL so the OpenCode service need not access object storage.
type FileAttachment struct {
	URI  string `json:"uri"`
	Name string `json:"name,omitempty"`
}

func (c *Client) PromptWithFiles(ctx context.Context, sessionID, text string, files []FileAttachment) error {
	return c.PromptWithDisplayText(ctx, sessionID, text, "", files)
}

// PromptWithDisplayText keeps server-side attachment context available to the
// model while preserving the user's original message for transcript display.
func (c *Client) PromptWithDisplayText(ctx context.Context, sessionID, text, displayText string, files []FileAttachment) error {
	if _, err := c.toolServers(ctx, sessionID, nil); err != nil {
		return err
	}
	return c.send(ctx, sessionID, text, displayText, files)
}

// send delivers a prompt without checking the tool servers.
func (c *Client) send(ctx context.Context, sessionID, text, displayText string, files []FileAttachment) error {
	var metadata map[string]string
	if displayText != "" {
		metadata = map[string]string{"nmc3_display_text": displayText}
	}
	return c.call(ctx, http.MethodPost, "/api/session/"+sessionID+"/prompt", struct {
		Text     string            `json:"text"`
		Files    []FileAttachment  `json:"files,omitempty"`
		Metadata map[string]string `json:"metadata,omitempty"`
	}{Text: text, Files: files, Metadata: metadata}, nil)
}

var (
	toolServerPoll = 200 * time.Millisecond
	// toolServerWait is longer than the startup limit in opencode.jsonc, after
	// which OpenCode itself reports the server as failed.
	toolServerWait = 90 * time.Second
)

// toolServers waits until none of the session's tool servers is still starting
// and names the ones that did not connect. OpenCode starts them in the
// background and answers without their tools until they are up, so the first
// prompt after a restart would otherwise run with none. The list is empty until
// OpenCode has read the directory's configuration, which always names servers.
// Only the needed servers count; nil means all of them.
func (c *Client) toolServers(ctx context.Context, sessionID string, needed map[string]bool) (down []string, err error) {
	if needed != nil && len(needed) == 0 {
		return nil, nil
	}
	session, err := c.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, toolServerWait)
	defer cancel()
	path := "/api/mcp?" + url.Values{"location[directory]": {session.Location.Directory}}.Encode()
	for {
		var out struct {
			Data []struct {
				Name   string `json:"name"`
				Status struct {
					Status string `json:"status"`
				} `json:"status"`
			} `json:"data"`
		}
		if err := c.call(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, err
		}
		starting := len(out.Data) == 0
		down = nil
		known := map[string]bool{}
		for _, server := range out.Data {
			known[server.Name] = true
			if needed != nil && !needed[server.Name] {
				continue
			}
			switch server.Status.Status {
			case "connected":
			case "pending":
				starting = true
			default:
				down = append(down, server.Name)
			}
		}
		for name := range needed {
			starting = starting || !known[name]
		}
		if !starting {
			return down, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(toolServerPoll):
		}
	}
}

// FileChange is one file of an edit awaiting a decision.
type FileChange struct {
	File   string `json:"file"`
	Patch  string `json:"patch"`
	Status string `json:"status,omitempty"`
}

type PermissionRequest struct {
	ID        string   `json:"id"`
	Action    string   `json:"action"`
	Resources []string `json:"resources"`
	// Metadata.Input is the exact tool input awaiting a decision.
	Metadata struct {
		Input json.RawMessage `json:"input,omitempty"`
		// Files are the proposed changes when the request is a file edit.
		Files []FileChange `json:"files,omitempty"`
	} `json:"metadata"`
}

func (c *Client) PermissionRequests(ctx context.Context, sessionID string) ([]PermissionRequest, error) {
	var out struct {
		Data []PermissionRequest `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/session/"+sessionID+"/permission", nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

func (c *Client) ReplyPermission(ctx context.Context, sessionID, requestID, decision string) error {
	return c.call(ctx, http.MethodPost, "/api/session/"+sessionID+"/permission/"+requestID+"/reply", map[string]string{"decision": decision}, nil)
}

// Wait blocks until the session idles. A 204 means idle; callers enforce the
// run deadline through ctx. No client timeout applies: the wait is long-lived
// by design and the context governs it.
func (c *Client) Wait(ctx context.Context, sessionID string) error {
	return c.callWithTimeout(ctx, http.MethodPost, "/api/experimental/session/"+sessionID+"/wait", nil, nil, 0)
}

func (c *Client) GetSession(ctx context.Context, sessionID string) (Session, error) {
	var out sessionEnvelope
	if err := c.call(ctx, http.MethodGet, "/api/session/"+sessionID, nil, &out); err != nil {
		return Session{}, err
	}
	return out.Data, nil
}

// Children lists the sessions a session has launched.
func (c *Client) Children(ctx context.Context, sessionID string) ([]string, error) {
	var out struct {
		Data []Session `json:"data"`
	}
	path := "/api/session?" + url.Values{"parentID": {sessionID}, "limit": {"200"}}.Encode()
	if err := c.call(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Data))
	for _, child := range out.Data {
		ids = append(ids, child.ID)
	}
	return ids, nil
}

func (c *Client) Messages(ctx context.Context, sessionID string) ([]Message, error) {
	var out messageEnvelope
	if err := c.call(ctx, http.MethodGet, "/api/session/"+sessionID+"/message", nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// Interrupt stops active execution in the OpenCode session. An idle session
// is a no-op on the server. Callers use it when a submitted limit is already
// exceeded so the session does not keep running tools or subagents.
func (c *Client) Interrupt(ctx context.Context, sessionID string) error {
	return c.call(ctx, http.MethodPost, "/api/session/"+sessionID+"/interrupt", nil, nil)
}
