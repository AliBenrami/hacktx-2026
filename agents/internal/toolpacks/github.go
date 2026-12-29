package toolpacks

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
)

const githubAccept = "application/vnd.github+json"

var githubHeaders = map[string]string{"Accept": githubAccept, "X-GitHub-Api-Version": "2022-11-28"}

// Login verifies a token and returns the account it belongs to.
func (r *Runner) GitHubLogin(ctx context.Context, token string) (string, error) {
	var me struct {
		Login string `json:"login"`
	}
	if err := r.getJSON(ctx, r.GitHubAPI+"/user", token, githubHeaders, &me); err != nil {
		return "", err
	}
	return me.Login, nil
}

func (r *Runner) github(ctx context.Context, cred Credential, tool string, a arguments) (any, error) {
	tok := cred.AccessToken
	switch tool {
	case "search_repositories":
		if err := a.require("query"); err != nil {
			return nil, err
		}
		var out struct {
			Total int `json:"total_count"`
			Items []struct {
				FullName    string `json:"full_name"`
				Description string `json:"description"`
				Stars       int    `json:"stargazers_count"`
				Language    string `json:"language"`
				URL         string `json:"html_url"`
				Private     bool   `json:"private"`
			} `json:"items"`
		}
		q := url.Values{"q": {a.str("query")}, "per_page": {fmt.Sprint(a.limit())}}
		if err := r.getJSON(ctx, r.GitHubAPI+"/search/repositories?"+q.Encode(), tok, githubHeaders, &out); err != nil {
			return nil, err
		}
		return map[string]any{"total": out.Total, "repositories": out.Items}, nil
	case "search_code":
		if err := a.require("query"); err != nil {
			return nil, err
		}
		var out struct {
			Total int `json:"total_count"`
			Items []struct {
				Path       string `json:"path"`
				URL        string `json:"html_url"`
				Repository struct {
					FullName string `json:"full_name"`
				} `json:"repository"`
			} `json:"items"`
		}
		q := url.Values{"q": {a.str("query")}, "per_page": {fmt.Sprint(a.limit())}}
		if err := r.getJSON(ctx, r.GitHubAPI+"/search/code?"+q.Encode(), tok, githubHeaders, &out); err != nil {
			return nil, err
		}
		results := make([]map[string]string, 0, len(out.Items))
		for _, it := range out.Items {
			results = append(results, map[string]string{"repository": it.Repository.FullName, "path": it.Path, "url": it.URL})
		}
		return map[string]any{"total": out.Total, "results": results}, nil
	case "get_file":
		if err := a.require("owner", "repo", "path"); err != nil {
			return nil, err
		}
		u := fmt.Sprintf("%s/repos/%s/%s/contents/%s", r.GitHubAPI, esc(a.str("owner")), esc(a.str("repo")), escPath(a.str("path")))
		if ref := a.str("ref"); ref != "" {
			u += "?ref=" + url.QueryEscape(ref)
		}
		var out struct {
			Type     string `json:"type"`
			Path     string `json:"path"`
			Size     int    `json:"size"`
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
			URL      string `json:"html_url"`
		}
		if err := r.getJSON(ctx, u, tok, githubHeaders, &out); err != nil {
			return nil, err
		}
		if out.Type != "file" || out.Encoding != "base64" {
			return nil, fmt.Errorf("%s is not a readable file (type %q)", a.str("path"), out.Type)
		}
		raw, err := base64.StdEncoding.DecodeString(stripNewlines(out.Content))
		if err != nil {
			return nil, fmt.Errorf("file content could not be decoded")
		}
		text, cut := truncate(string(raw))
		return map[string]any{"path": out.Path, "size": out.Size, "url": out.URL, "truncated": cut, "content": text}, nil
	case "list_issues", "list_pull_requests":
		if err := a.require("owner", "repo"); err != nil {
			return nil, err
		}
		state := a.str("state")
		if state != "closed" && state != "all" {
			state = "open"
		}
		kind := "issues"
		if tool == "list_pull_requests" {
			kind = "pulls"
		}
		u := fmt.Sprintf("%s/repos/%s/%s/%s?state=%s&per_page=%d", r.GitHubAPI, esc(a.str("owner")), esc(a.str("repo")), kind, state, a.limit())
		if into := a.str("base"); into != "" && kind == "pulls" {
			u += "&base=" + url.QueryEscape(into)
		}
		var out []struct {
			Number      int                    `json:"number"`
			Title       string                 `json:"title"`
			State       string                 `json:"state"`
			URL         string                 `json:"html_url"`
			User        struct{ Login string } `json:"user"`
			PullRequest *struct{}              `json:"pull_request"`
		}
		if err := r.getJSON(ctx, u, tok, githubHeaders, &out); err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(out))
		for _, it := range out {
			if kind == "issues" && it.PullRequest != nil {
				continue // the issues API also returns pull requests
			}
			items = append(items, map[string]any{"number": it.Number, "title": it.Title, "state": it.State, "author": it.User.Login, "url": it.URL})
		}
		return map[string]any{kind: items}, nil
	case "get_issue":
		if err := a.require("owner", "repo", "number"); err != nil {
			return nil, err
		}
		u := fmt.Sprintf("%s/repos/%s/%s/issues/%d", r.GitHubAPI, esc(a.str("owner")), esc(a.str("repo")), a.number("number"))
		var out struct {
			Number      int                     `json:"number"`
			Title       string                  `json:"title"`
			State       string                  `json:"state"`
			Body        string                  `json:"body"`
			URL         string                  `json:"html_url"`
			User        struct{ Login string }  `json:"user"`
			Labels      []struct{ Name string } `json:"labels"`
			PullRequest *struct{}               `json:"pull_request"`
		}
		if err := r.getJSON(ctx, u, tok, githubHeaders, &out); err != nil {
			return nil, err
		}
		if out.PullRequest != nil && a.str("base") != "" {
			return nil, fmt.Errorf("this number is a pull request; read it with get_pull_request")
		}
		body, cut := truncate(out.Body)
		labels := make([]string, 0, len(out.Labels))
		for _, l := range out.Labels {
			labels = append(labels, l.Name)
		}
		return map[string]any{"number": out.Number, "title": out.Title, "state": out.State, "author": out.User.Login, "labels": labels, "url": out.URL, "truncated": cut, "body": body}, nil
	}
	if err := a.require("owner", "repo"); err != nil {
		return nil, err
	}
	base := fmt.Sprintf("%s/repos/%s/%s", r.GitHubAPI, esc(a.str("owner")), esc(a.str("repo")))
	switch tool {
	case "get_pull_request":
		if err := a.require("number"); err != nil {
			return nil, err
		}
		return r.githubPullRequest(ctx, tok, base, a.number("number"), a.str("base"))
	case "list_commits":
		q := url.Values{"per_page": {fmt.Sprint(a.limit())}}
		if ref := a.str("ref"); ref != "" {
			q.Set("sha", ref)
		}
		if path := a.str("path"); path != "" {
			q.Set("path", path)
		}
		var out []struct {
			SHA    string `json:"sha"`
			URL    string `json:"html_url"`
			Commit struct {
				Message string `json:"message"`
				Author  struct {
					Name string `json:"name"`
					Date string `json:"date"`
				} `json:"author"`
			} `json:"commit"`
		}
		if err := r.getJSON(ctx, base+"/commits?"+q.Encode(), tok, githubHeaders, &out); err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(out))
		for _, it := range out {
			items = append(items, map[string]any{"sha": it.SHA, "message": it.Commit.Message, "author": it.Commit.Author.Name, "date": it.Commit.Author.Date, "url": it.URL})
		}
		return map[string]any{"commits": items}, nil
	case "list_checks":
		ref := a.str("ref")
		if ref == "" {
			ref = "HEAD"
		}
		var out struct {
			Total  int `json:"total_count"`
			Checks []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				URL        string `json:"html_url"`
				Output     struct {
					Title   string `json:"title"`
					Summary string `json:"summary"`
				} `json:"output"`
			} `json:"check_runs"`
		}
		if err := r.getJSON(ctx, base+"/commits/"+esc(ref)+"/check-runs?per_page=50", tok, githubHeaders, &out); err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(out.Checks))
		for _, it := range out.Checks {
			items = append(items, map[string]any{"name": it.Name, "status": it.Status, "conclusion": it.Conclusion, "title": it.Output.Title, "summary": clipText(it.Output.Summary, 1000), "url": it.URL})
		}
		return map[string]any{"total": out.Total, "checks": items}, nil
	case "create_issue", "add_comment":
		target, body := base+"/issues", map[string]string{"title": a.str("title"), "body": a.str("body")}
		if tool == "add_comment" {
			if err := a.require("number", "body"); err != nil {
				return nil, err
			}
			target, body = fmt.Sprintf("%s/issues/%d/comments", base, a.number("number")), map[string]string{"body": a.str("body")}
		} else if err := a.require("title", "body"); err != nil {
			return nil, err
		}
		var out struct {
			Number int    `json:"number,omitempty"`
			URL    string `json:"html_url"`
		}
		if err := r.postJSON(ctx, target, tok, githubHeaders, body, &out); err != nil {
			return nil, err
		}
		result := map[string]any{"created": true, "url": out.URL}
		if out.Number > 0 {
			result["number"] = out.Number
		}
		return result, nil
	}
	return nil, fmt.Errorf("unknown tool github.%s", tool)
}

// githubPullRequest returns the description and as much of the diff as fits.
// Files that do not fit are still listed, so the reader knows what is missing.
func (r *Runner) githubPullRequest(ctx context.Context, tok, base string, number int, into string) (any, error) {
	var pr struct {
		Number    int                    `json:"number"`
		Title     string                 `json:"title"`
		State     string                 `json:"state"`
		Body      string                 `json:"body"`
		URL       string                 `json:"html_url"`
		Draft     bool                   `json:"draft"`
		Merged    bool                   `json:"merged"`
		Additions int                    `json:"additions"`
		Deletions int                    `json:"deletions"`
		Changed   int                    `json:"changed_files"`
		User      struct{ Login string } `json:"user"`
		Head      struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	path := fmt.Sprintf("%s/pulls/%d", base, number)
	if err := r.getJSON(ctx, path, tok, githubHeaders, &pr); err != nil {
		return nil, err
	}
	if into != "" && pr.Base.Ref != into {
		return nil, fmt.Errorf("pull request %d does not target %s", number, into)
	}
	var files []struct {
		Filename string `json:"filename"`
		Status   string `json:"status"`
		Patch    string `json:"patch"`
	}
	if err := r.getJSON(ctx, path+"/files?per_page=100", tok, githubHeaders, &files); err != nil {
		return nil, err
	}
	diff := newDiff()
	for _, f := range files {
		diff.add(f.Filename, f.Status, f.Patch)
	}
	return map[string]any{
		"number": pr.Number, "title": pr.Title, "state": pr.State, "draft": pr.Draft, "merged": pr.Merged, "author": pr.User.Login,
		"head": pr.Head.Ref, "head_sha": pr.Head.SHA, "base": pr.Base.Ref, "body": clipText(pr.Body, 8000), "url": pr.URL,
		"additions": pr.Additions, "deletions": pr.Deletions, "changed_files": pr.Changed,
		"files": diff.files, "truncated": diff.cut || pr.Changed > len(files),
	}, nil
}

// diffList keeps a change within what a model can read at once.
type diffList struct {
	files []map[string]any
	left  int
	cut   bool
}

func newDiff() *diffList { return &diffList{files: []map[string]any{}, left: 60 << 10} }

func (d *diffList) add(path, status, patch string) {
	file := map[string]any{"path": path, "status": status}
	switch {
	case patch == "":
		file["note"] = "no text diff available"
	case len(patch) > d.left:
		file["note"] = "diff omitted, too large"
		d.cut = true
	default:
		file["patch"] = patch
		d.left -= len(patch)
	}
	d.files = append(d.files, file)
}

func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
