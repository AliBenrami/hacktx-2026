package opencode

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"sort"
	"time"

	"github.com/khangdoan514/hacktx-2026/agents/internal/contracts"
	"github.com/khangdoan514/hacktx-2026/agents/internal/demomodel"
)

var modelRetry = time.Second

// Models lists the chat models OpenCode has enabled for this workspace. The
// service default comes first, even when OpenCode does not list it, so a
// misconfigured default is visible instead of silently missing.
func (c *Coordinator) Models(ctx context.Context) (contracts.ModelsResponse, error) {
	listed, err := c.client.Models(ctx, c.workdir)
	// OpenCode answers with an empty list while it is still loading a directory.
	for try := 0; err == nil && len(listed) == 0 && try < 3; try++ {
		select {
		case <-ctx.Done():
			return contracts.ModelsResponse{}, ctx.Err()
		case <-time.After(modelRetry):
		}
		listed, err = c.client.Models(ctx, c.workdir)
	}
	if err != nil {
		return contracts.ModelsResponse{}, err
	}
	out := contracts.ModelsResponse{Default: c.defaultModel, Models: []contracts.ModelOption{}}
	if os.Getenv("NMC3_DEMO_MODEL_URL") != "" {
		// Each run's own configuration adds this one, so OpenCode does not list it.
		demo := modelInfo{ID: demomodel.ModelID, ProviderID: demomodel.ProviderID, Name: "Scripted demo (no AI)", Enabled: true}
		demo.Capabilities.Tools = true
		listed = append(listed, demo)
	}
	found := false
	for _, model := range listed {
		id := model.ProviderID + "/" + model.ID
		if !model.Enabled || !contracts.ValidModelID(id) {
			continue
		}
		found = found || id == c.defaultModel
		name := model.Name
		if name == "" {
			name = id
		}
		out.Models = append(out.Models, contracts.ModelOption{ID: id, Name: name, Tools: model.Capabilities.Tools})
	}
	if !found {
		out.Models = append(out.Models, contracts.ModelOption{ID: c.defaultModel, Name: c.defaultModel, Tools: true})
	}
	sort.SliceStable(out.Models, func(i, j int) bool {
		a, b := out.Models[i], out.Models[j]
		if (a.ID == c.defaultModel) != (b.ID == c.defaultModel) {
			return a.ID == c.defaultModel
		}
		return a.Name < b.Name
	})
	return out, nil
}

type modelInfo struct {
	ID           string `json:"id"`
	ProviderID   string `json:"providerID"`
	Name         string `json:"name"`
	Enabled      bool   `json:"enabled"`
	Capabilities struct {
		Tools bool `json:"tools"`
	} `json:"capabilities"`
}

// Models returns every model OpenCode knows in one directory.
func (c *Client) Models(ctx context.Context, directory string) ([]modelInfo, error) {
	var out struct {
		Data []modelInfo `json:"data"`
	}
	path := "/api/model?" + url.Values{"location[directory]": {directory}}.Encode()
	if err := c.call(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}
