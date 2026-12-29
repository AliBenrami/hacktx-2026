package toolpacks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
)

type sentryOrganization struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

func (r *Runner) sentryOrganizations(ctx context.Context, token string) ([]sentryOrganization, error) {
	out := []sentryOrganization{}
	err := r.getJSON(ctx, r.SentryAPI+"/organizations/", token, nil, &out)
	return out, err
}

func (r *Runner) sentryAccount(ctx context.Context, token string) (string, error) {
	orgs, err := r.sentryOrganizations(ctx, token)
	if err != nil {
		return "", err
	}
	if len(orgs) == 0 {
		return "", errors.New("the token cannot see any organization")
	}
	return orgs[0].Name, nil
}

func (r *Runner) sentry(ctx context.Context, token, tool string, a arguments) (any, error) {
	if tool == "list_organizations" {
		orgs, err := r.sentryOrganizations(ctx, token)
		if err != nil {
			return nil, err
		}
		return map[string]any{"organizations": orgs}, nil
	}
	if err := a.require("organization"); err != nil {
		return nil, err
	}
	base := r.SentryAPI + "/organizations/" + esc(a.str("organization")) + "/issues/"
	switch tool {
	case "search_issues":
		q := url.Values{"query": {firstNonEmpty(a.str("query"), "is:unresolved")}, "limit": {fmt.Sprint(a.limit())}}
		var out []struct {
			ID        string `json:"id"`
			ShortID   string `json:"shortId"`
			Title     string `json:"title"`
			Culprit   string `json:"culprit"`
			Level     string `json:"level"`
			Status    string `json:"status"`
			Count     string `json:"count"`
			Users     int    `json:"userCount"`
			FirstSeen string `json:"firstSeen"`
			LastSeen  string `json:"lastSeen"`
			URL       string `json:"permalink"`
			Project   struct {
				Slug string `json:"slug"`
			} `json:"project"`
		}
		if err := r.getJSON(ctx, base+"?"+q.Encode(), token, nil, &out); err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(out))
		for _, it := range out {
			items = append(items, map[string]any{"issue_id": it.ID, "short_id": it.ShortID, "title": it.Title, "culprit": it.Culprit, "level": it.Level, "status": it.Status, "events": it.Count, "users": it.Users, "project": it.Project.Slug, "first_seen": it.FirstSeen, "last_seen": it.LastSeen, "url": it.URL})
		}
		return map[string]any{"issues": items}, nil
	case "get_latest_event":
		if err := a.require("issue_id"); err != nil {
			return nil, err
		}
		var event struct {
			ID      string `json:"eventID"`
			Title   string `json:"title"`
			Message string `json:"message"`
			Created string `json:"dateCreated"`
			Tags    []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"tags"`
			Entries []struct {
				Type string          `json:"type"`
				Data json.RawMessage `json:"data"`
			} `json:"entries"`
		}
		if err := r.getJSON(ctx, base+esc(a.str("issue_id"))+"/events/latest/", token, nil, &event); err != nil {
			return nil, err
		}
		// The event also carries the affected person's name, email and address.
		// An agent does not need them to explain an error, so they are left out.
		tags := map[string]string{}
		for _, t := range event.Tags {
			switch t.Key {
			case "environment", "release", "level", "browser", "os", "runtime", "handled", "transaction", "server_name":
				tags[t.Key] = t.Value
			}
		}
		exceptions := []map[string]any{}
		for _, entry := range event.Entries {
			if entry.Type == "exception" {
				exceptions = append(exceptions, sentryExceptions(entry.Data)...)
			}
		}
		return map[string]any{"event_id": event.ID, "title": event.Title, "message": clipText(event.Message, 2000), "created_at": event.Created, "tags": tags, "exceptions": exceptions}, nil
	}
	return nil, fmt.Errorf("unknown tool sentry.%s", tool)
}

func sentryExceptions(raw json.RawMessage) []map[string]any {
	var data struct {
		Values []struct {
			Type  string `json:"type"`
			Value string `json:"value"`
			Stack *struct {
				Frames []struct {
					Function string `json:"function"`
					File     string `json:"filename"`
					Line     int    `json:"lineNo"`
					InApp    bool   `json:"inApp"`
				} `json:"frames"`
			} `json:"stacktrace"`
		} `json:"values"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return nil
	}
	out := []map[string]any{}
	for _, v := range data.Values {
		frames := []string{}
		if v.Stack != nil {
			// Sentry lists the failing call last; the reader wants it first.
			for i := len(v.Stack.Frames) - 1; i >= 0 && len(frames) < 20; i-- {
				f := v.Stack.Frames[i]
				line := fmt.Sprintf("%s:%d in %s", f.File, f.Line, f.Function)
				if f.InApp {
					line += " (your code)"
				}
				frames = append(frames, line)
			}
		}
		out = append(out, map[string]any{"type": v.Type, "value": clipText(v.Value, 1000), "frames": frames})
	}
	return out
}
