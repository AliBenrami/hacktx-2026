package toolpacks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// linearQuery runs one GraphQL operation. A personal API key is sent as is,
// without the Bearer prefix.
func (r *Runner) linearQuery(ctx context.Context, token, query string, variables map[string]any, out any) error {
	body, err := r.request(ctx, http.MethodPost, r.LinearAPI, token, nil, map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message    string `json:"message"`
			Extensions struct {
				Presentable string `json:"userPresentableMessage"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return errors.New("Linear returned an invalid response")
	}
	if len(envelope.Errors) > 0 {
		first := envelope.Errors[0]
		return errors.New("Linear refused the request: " + clipText(firstNonEmpty(first.Extensions.Presentable, first.Message), 200))
	}
	return json.Unmarshal(envelope.Data, out)
}

const (
	linearViewer      = `query { viewer { email organization { name } } }`
	linearSearch      = `query($term: String!, $first: Int!) { searchIssues(term: $term, first: $first) { nodes { identifier title url priorityLabel updatedAt state { name } assignee { name } team { key } } } }`
	linearIssue       = `query($id: String!) { issue(id: $id) { identifier title description url priorityLabel updatedAt state { name } assignee { name } team { key } labels { nodes { name } } comments(first: 20) { nodes { body createdAt user { name } } } } }`
	linearTeams       = `query($first: Int!) { teams(first: $first) { nodes { key name } } }`
	linearTeamByKey   = `query($key: String!) { teams(filter: { key: { eq: $key } }, first: 1) { nodes { id } } }`
	linearCreateIssue = `mutation($input: IssueCreateInput!) { issueCreate(input: $input) { success issue { identifier title url } } }`
	linearAddComment  = `mutation($input: CommentCreateInput!) { commentCreate(input: $input) { success comment { url } } }`
)

func (r *Runner) linearAccount(ctx context.Context, token string) (string, error) {
	var out struct {
		Viewer struct {
			Email        string
			Organization struct{ Name string }
		}
	}
	if err := r.linearQuery(ctx, token, linearViewer, nil, &out); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s (%s)", out.Viewer.Email, out.Viewer.Organization.Name), nil
}

type linearNamed struct {
	Name string `json:"name"`
}

type linearIssueRow struct {
	Identifier string       `json:"identifier"`
	Title      string       `json:"title"`
	URL        string       `json:"url"`
	Priority   string       `json:"priorityLabel"`
	UpdatedAt  string       `json:"updatedAt"`
	State      *linearNamed `json:"state"`
	Assignee   *linearNamed `json:"assignee"`
	Team       struct {
		Key string `json:"key"`
	} `json:"team"`
}

func (i linearIssueRow) view() map[string]any {
	name := func(n *linearNamed) string {
		if n == nil {
			return ""
		}
		return n.Name
	}
	return map[string]any{"issue": i.Identifier, "title": i.Title, "url": i.URL, "priority": i.Priority, "updated_at": i.UpdatedAt, "state": name(i.State), "assignee": name(i.Assignee), "team": i.Team.Key}
}

func (r *Runner) linear(ctx context.Context, token, tool string, a arguments) (any, error) {
	switch tool {
	case "search_issues":
		if err := a.require("query"); err != nil {
			return nil, err
		}
		var out struct {
			SearchIssues struct{ Nodes []linearIssueRow }
		}
		if err := r.linearQuery(ctx, token, linearSearch, map[string]any{"term": a.str("query"), "first": a.limit()}, &out); err != nil {
			return nil, err
		}
		issues := make([]map[string]any, 0, len(out.SearchIssues.Nodes))
		for _, issue := range out.SearchIssues.Nodes {
			issues = append(issues, issue.view())
		}
		return map[string]any{"issues": issues}, nil
	case "get_issue":
		if err := a.require("issue"); err != nil {
			return nil, err
		}
		var out struct {
			Issue struct {
				linearIssueRow
				Description string
				Labels      struct{ Nodes []linearNamed }
				Comments    struct {
					Nodes []struct {
						Body      string
						CreatedAt string
						User      *linearNamed
					}
				}
			}
		}
		if err := r.linearQuery(ctx, token, linearIssue, map[string]any{"id": a.str("issue")}, &out); err != nil {
			return nil, err
		}
		view := out.Issue.view()
		view["description"] = clipText(out.Issue.Description, 20000)
		labels := []string{}
		for _, label := range out.Issue.Labels.Nodes {
			labels = append(labels, label.Name)
		}
		view["labels"] = labels
		comments := []map[string]any{}
		for _, c := range out.Issue.Comments.Nodes {
			author := ""
			if c.User != nil {
				author = c.User.Name
			}
			comments = append(comments, map[string]any{"author": author, "created_at": c.CreatedAt, "body": clipText(c.Body, 2000)})
		}
		view["comments"] = comments
		return view, nil
	case "list_teams":
		var out struct {
			Teams struct {
				Nodes []struct {
					Key  string `json:"key"`
					Name string `json:"name"`
				}
			}
		}
		if err := r.linearQuery(ctx, token, linearTeams, map[string]any{"first": a.limit()}, &out); err != nil {
			return nil, err
		}
		return map[string]any{"teams": out.Teams.Nodes}, nil
	case "create_issue":
		if err := a.require("team", "title", "body"); err != nil {
			return nil, err
		}
		var teams struct {
			Teams struct{ Nodes []struct{ ID string } }
		}
		if err := r.linearQuery(ctx, token, linearTeamByKey, map[string]any{"key": a.str("team")}, &teams); err != nil {
			return nil, err
		}
		if len(teams.Teams.Nodes) == 0 {
			return nil, fmt.Errorf("there is no Linear team with the key %q; use list_teams", a.str("team"))
		}
		var out struct {
			IssueCreate struct {
				Success bool
				Issue   *struct{ Identifier, URL string }
			}
		}
		input := map[string]any{"teamId": teams.Teams.Nodes[0].ID, "title": a.str("title"), "description": a.str("body")}
		if err := r.linearQuery(ctx, token, linearCreateIssue, map[string]any{"input": input}, &out); err != nil {
			return nil, err
		}
		if !out.IssueCreate.Success || out.IssueCreate.Issue == nil {
			return nil, errors.New("Linear did not create the issue")
		}
		return map[string]any{"created": true, "issue": out.IssueCreate.Issue.Identifier, "url": out.IssueCreate.Issue.URL}, nil
	case "add_comment":
		if err := a.require("issue", "body"); err != nil {
			return nil, err
		}
		var out struct {
			CommentCreate struct {
				Success bool
				Comment *struct{ URL string }
			}
		}
		input := map[string]any{"issueId": a.str("issue"), "body": a.str("body")}
		if err := r.linearQuery(ctx, token, linearAddComment, map[string]any{"input": input}, &out); err != nil {
			return nil, err
		}
		if !out.CommentCreate.Success || out.CommentCreate.Comment == nil {
			return nil, errors.New("Linear did not add the comment")
		}
		return map[string]any{"created": true, "url": out.CommentCreate.Comment.URL}, nil
	}
	return nil, fmt.Errorf("unknown tool linear.%s", tool)
}
