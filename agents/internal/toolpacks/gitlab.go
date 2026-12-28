package toolpacks

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
)

func (r *Runner) gitlabAccount(ctx context.Context, token string) (string, error) {
	var me struct {
		Username string `json:"username"`
	}
	if err := r.getJSON(ctx, r.GitLabAPI+"/user", token, nil, &me); err != nil {
		return "", err
	}
	return me.Username, nil
}

func (r *Runner) gitlab(ctx context.Context, token, tool string, a arguments) (any, error) {
	limit := fmt.Sprint(a.limit())
	if tool == "search_projects" {
		if err := a.require("query"); err != nil {
			return nil, err
		}
		var out []struct {
			Path        string `json:"path_with_namespace"`
			Description string `json:"description"`
			URL         string `json:"web_url"`
			Branch      string `json:"default_branch"`
			Stars       int    `json:"star_count"`
		}
		q := url.Values{"search": {a.str("query")}, "per_page": {limit}, "order_by": {"last_activity_at"}}
		if err := r.getJSON(ctx, r.GitLabAPI+"/projects?"+q.Encode(), token, nil, &out); err != nil {
			return nil, err
		}
		projects := make([]map[string]any, 0, len(out))
		for _, p := range out {
			projects = append(projects, map[string]any{"project": p.Path, "description": clipText(p.Description, 400), "url": p.URL, "default_branch": p.Branch, "stars": p.Stars})
		}
		return map[string]any{"projects": projects}, nil
	}

	if err := a.require("project"); err != nil {
		return nil, err
	}
	base := r.GitLabAPI + "/projects/" + esc(a.str("project"))
	type row struct {
		Number int    `json:"iid"`
		Title  string `json:"title"`
		State  string `json:"state"`
		URL    string `json:"web_url"`
		Author struct {
			Username string `json:"username"`
		} `json:"author"`
	}
	switch tool {
	case "get_file":
		if err := a.require("path"); err != nil {
			return nil, err
		}
		ref := firstNonEmpty(a.str("ref"), "HEAD")
		var out struct {
			Path    string `json:"file_path"`
			Size    int    `json:"size"`
			Content string `json:"content"`
		}
		if err := r.getJSON(ctx, base+"/repository/files/"+esc(a.str("path"))+"?ref="+url.QueryEscape(ref), token, nil, &out); err != nil {
			return nil, err
		}
		raw, err := base64.StdEncoding.DecodeString(out.Content)
		if err != nil {
			return nil, errors.New("file content could not be decoded")
		}
		text, cut := truncate(string(raw))
		return map[string]any{"path": out.Path, "size": out.Size, "ref": ref, "truncated": cut, "content": text}, nil
	case "list_issues", "list_merge_requests":
		kind := "issues"
		if tool == "list_merge_requests" {
			kind = "merge_requests"
		}
		state := a.str("state")
		if state != "closed" && state != "all" && (state != "merged" || kind == "issues") {
			state = "opened"
		}
		var out []row
		if err := r.getJSON(ctx, base+"/"+kind+"?state="+state+"&per_page="+limit, token, nil, &out); err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(out))
		for _, it := range out {
			items = append(items, map[string]any{"number": it.Number, "title": it.Title, "state": it.State, "author": it.Author.Username, "url": it.URL})
		}
		return map[string]any{kind: items}, nil
	case "get_merge_request":
		if err := a.require("number"); err != nil {
			return nil, err
		}
		path := fmt.Sprintf("%s/merge_requests/%d", base, a.number("number"))
		var mr struct {
			row
			Description string `json:"description"`
			Source      string `json:"source_branch"`
			Target      string `json:"target_branch"`
		}
		if err := r.getJSON(ctx, path, token, nil, &mr); err != nil {
			return nil, err
		}
		var files []struct {
			Path    string `json:"new_path"`
			Diff    string `json:"diff"`
			New     bool   `json:"new_file"`
			Deleted bool   `json:"deleted_file"`
			Renamed bool   `json:"renamed_file"`
		}
		const page = 100
		if err := r.getJSON(ctx, fmt.Sprintf("%s/diffs?per_page=%d", path, page), token, nil, &files); err != nil {
			return nil, err
		}
		diff := newDiff()
		for _, f := range files {
			status := "modified"
			switch {
			case f.New:
				status = "added"
			case f.Deleted:
				status = "removed"
			case f.Renamed:
				status = "renamed"
			}
			diff.add(f.Path, status, f.Diff)
		}
		return map[string]any{
			"number": mr.Number, "title": mr.Title, "state": mr.State, "author": mr.Author.Username, "url": mr.URL,
			"source_branch": mr.Source, "target_branch": mr.Target, "body": clipText(mr.Description, 8000),
			"files": diff.files, "truncated": diff.cut || len(files) == page,
		}, nil
	case "list_pipelines":
		q := url.Values{"per_page": {limit}}
		if ref := a.str("ref"); ref != "" {
			q.Set("ref", ref)
		}
		var out []struct {
			ID     int    `json:"id"`
			Status string `json:"status"`
			Ref    string `json:"ref"`
			SHA    string `json:"sha"`
			URL    string `json:"web_url"`
			At     string `json:"updated_at"`
		}
		if err := r.getJSON(ctx, base+"/pipelines?"+q.Encode(), token, nil, &out); err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(out))
		for _, it := range out {
			items = append(items, map[string]any{"id": it.ID, "status": it.Status, "ref": it.Ref, "sha": it.SHA, "url": it.URL, "updated_at": it.At})
		}
		return map[string]any{"pipelines": items}, nil
	}
	return nil, fmt.Errorf("unknown tool gitlab.%s", tool)
}
