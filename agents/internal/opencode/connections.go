package opencode

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/khangdoan514/hacktx-2026/agents/internal/demomodel"
	"github.com/khangdoan514/hacktx-2026/agents/internal/toolpacks"
)

// Each employee has a separate MCP location, so shared OpenCode processes never
// select another employee's credentials. Only paths, not tokens, enter config.
// profiles are extra agent entries for this session's configuration.
func connectionProject(source, owner string, profiles map[string]any) (string, error) {
	source, err := filepath.Abs(source)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(source, "opencode.jsonc"))
	if err != nil {
		return "", err
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(stripJSONC(string(raw))), &cfg); err != nil {
		return "", err
	}
	if len(profiles) > 0 {
		agents, ok := cfg["agents"].(map[string]any)
		if !ok {
			return "", fmt.Errorf("workspace agent configuration is missing")
		}
		for name, profile := range profiles {
			agents[name] = profile
		}
	}
	addDemoProvider(cfg)
	base, err := toolsDir(source)
	if err != nil {
		return "", err
	}
	store := toolpacks.NewStore(base)
	if owner != "" {
		store = store.ForOwner(owner)
	}
	environment := map[string]string{"NMC3_TOOLS_DIR": store.Directory()}
	for _, key := range toolpacks.ServiceURLs {
		if value := os.Getenv(key); value != "" {
			environment[key] = value
		}
	}
	if err := scopeEnvironment(base, environment); err != nil {
		return "", err
	}
	merged, err := json.Marshal([]any{cfg, environment})
	if err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte(owner + "\x00" + source + "\x00" + string(merged)))
	dir := filepath.Join(base, "projects", fmt.Sprintf("%x", key))
	// The host OpenCode service starts these servers, not this process. In
	// Compose the agent image has no Go, so leave "go" for the host PATH.
	goPath, err := exec.LookPath("go")
	if err != nil {
		goPath = "go"
	}
	mcp, ok := cfg["mcp"].(map[string]any)
	if !ok {
		return "", fmt.Errorf("workspace MCP configuration is missing")
	}
	servers, ok := mcp["servers"].(map[string]any)
	if !ok {
		return "", fmt.Errorf("workspace MCP servers are missing")
	}
	for name, value := range servers {
		server, ok := value.(map[string]any)
		if !ok {
			return "", fmt.Errorf("invalid MCP server: %s", name)
		}
		if server["type"] != "local" {
			continue
		}
		server["cwd"] = source
		if command, ok := server["command"].([]any); ok && len(command) > 0 && command[0] == "go" {
			command[0] = goPath
		}
		if name == "tools" {
			server["environment"] = environment
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(body)
	closeErr := f.Close()
	if writeErr != nil {
		return "", writeErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := os.Rename(f.Name(), filepath.Join(dir, "opencode.jsonc")); err != nil {
		return "", err
	}
	return dir, nil
}

func toolsDir(source string) (string, error) {
	base := os.Getenv("NMC3_TOOLS_DIR")
	if base == "" {
		base = filepath.Join(source, ".nmc3")
	}
	return filepath.Abs(base)
}

// scopeEnvironment gives the tools server what it needs to resolve a run's
// repository scope. OpenCode may run on another host or without this process's
// environment, so it cannot be inherited. The token goes in a private file,
// never in the generated config, which a session is able to read.
func scopeEnvironment(base string, environment map[string]string) error {
	endpoint := os.Getenv("NMC3_TOOLS_APP_API_URL")
	if endpoint == "" {
		endpoint = os.Getenv("NMC3_APP_API_URL")
	}
	token := os.Getenv("NMC3_INTERNAL_TOKEN")
	if endpoint == "" || token == "" {
		return nil
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	path := filepath.Join(base, "internal-token")
	if current, err := os.ReadFile(path); err != nil || string(current) != token {
		if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
			return err
		}
	}
	environment["NMC3_APP_API_URL"] = endpoint
	environment["NMC3_INTERNAL_TOKEN_FILE"] = path
	return nil
}

// addDemoProvider registers the scripted model when the server enables it.
func addDemoProvider(cfg map[string]any) {
	endpoint := os.Getenv("NMC3_DEMO_MODEL_URL")
	if endpoint == "" {
		return
	}
	providers, _ := cfg["providers"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
		cfg["providers"] = providers
	}
	providers[demomodel.ProviderID] = map[string]any{
		"name": "Scripted demo", "package": "@opencode/ai/providers/openai-compatible",
		"settings": map[string]string{"baseURL": endpoint, "apiKey": "demo"},
		"models": map[string]any{demomodel.ModelID: map[string]any{
			"modelID":      demomodel.ModelID,
			"capabilities": map[string]any{"tools": true, "input": []string{"text"}, "output": []string{"text"}},
			"limit":        map[string]int{"context": 200000, "output": 8192},
		}},
	}
}

// ErrUnownedSession marks a session created before owners were recorded in
// OpenCode metadata. Callers may accept it only after their own owner check.
var ErrUnownedSession = errors.New("session has no recorded owner")

func (c *Client) AuthorizeSession(ctx context.Context, sessionID string) error {
	owner := toolpacks.ContextOwner(ctx)
	if owner == "" {
		return nil
	}
	var out struct {
		Data struct {
			Metadata map[string]any `json:"metadata"`
		} `json:"data"`
	}
	if err := c.call(ctx, "GET", "/api/session/"+sessionID, nil, &out); err != nil {
		return err
	}
	got, tagged := out.Data.Metadata["nmc3_owner"]
	if !tagged {
		return ErrUnownedSession
	}
	if got != owner {
		return fmt.Errorf("thread does not belong to this employee")
	}
	return nil
}
