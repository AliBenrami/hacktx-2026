// Package demomodel is a scripted stand-in for a language model. It speaks the
// OpenAI chat-completions protocol, so OpenCode treats it like any provider:
// tools, approvals, delegation and limits are all real. Only the decisions are
// scripted, and every answer says so. It lets someone try the console without a
// model key, and gives tests a repeatable run.
package demomodel

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	ProviderID = "demo"
	ModelID    = "scripted"
	// Notice starts every answer, so scripted text is never mistaken for a model's.
	Notice = "Scripted demo, no AI model was used."
)

type message struct {
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	ToolCalls []toolCall      `json:"tool_calls,omitempty"`
	AnswersID string          `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type tool struct {
	Function struct {
		Name       string `json:"name"`
		Parameters struct {
			Properties map[string]struct {
				Type string `json:"type"`
			} `json:"properties"`
			Required []string `json:"required"`
		} `json:"parameters"`
	} `json:"function"`
}

type request struct {
	Stream   bool      `json:"stream"`
	Messages []message `json:"messages"`
	Tools    []tool    `json:"tools"`
}

// Handler serves POST /v1/chat/completions.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req request
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req) != nil {
			http.Error(w, `{"error":{"message":"invalid request"}}`, http.StatusBadRequest)
			return
		}
		text, calls := decide(req)
		reply(w, req, text, calls)
	})
	return mux
}

func reply(w http.ResponseWriter, req request, text string, calls []toolCall) {
	finish := "stop"
	if len(calls) > 0 {
		finish = "tool_calls"
	}
	in := 0
	for _, m := range req.Messages {
		in += len(m.Content) / 4
	}
	usage := map[string]int{"prompt_tokens": in, "completion_tokens": len(text)/4 + 12*len(calls), "total_tokens": in + len(text)/4 + 12*len(calls)}
	body := map[string]any{"role": "assistant", "content": text}
	if len(calls) > 0 {
		body["tool_calls"] = calls
	}
	envelope := func(kind string, choices any) map[string]any {
		return map[string]any{"id": "demo-" + strconv.FormatInt(time.Now().UnixNano(), 36), "object": kind, "created": time.Now().Unix(), "model": ModelID, "choices": choices}
	}
	if !req.Stream {
		out := envelope("chat.completion", []any{map[string]any{"index": 0, "message": body, "finish_reason": finish}})
		out["usage"] = usage
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	send(envelope("chat.completion.chunk", []any{map[string]any{"index": 0, "delta": body, "finish_reason": nil}}))
	send(envelope("chat.completion.chunk", []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}))
	last := envelope("chat.completion.chunk", []any{})
	last["usage"] = usage
	send(last)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
}

var (
	agentLine     = regexp.MustCompile(`(?m)^- agent (\S+)`)
	stageLine     = regexp.MustCompile(`(?m)^\d+\. ([a-z0-9][a-z0-9 _-]*?)(?: \(in parallel\))?$`)
	repoRef       = regexp.MustCompile(`\b([A-Za-z0-9][\w-]*)/([\w.-]*\w)\b`)
	numberRef     = regexp.MustCompile(`#(\d+)`)
	urlRef        = regexp.MustCompile(`https?://[^\s"'<>\\)]+`)
	teamRef       = regexp.MustCompile(`\bteam ([A-Z][A-Z0-9]*)\b`)
	orgRef        = regexp.MustCompile(`\borg(?:anization)? ([a-z0-9-]+)\b`)
	backgroundTag = regexp.MustCompile(`</?background-result[^>]*>`)
	inputLine     = regexp.MustCompile(`(?m)^Input \(JSON\): (.+)$`)
)

// decide picks the next step from the conversation so far: delegate stage by
// stage, else use each tool it can fill in once, else answer.
func decide(req request) (string, []toolCall) {
	var all, user strings.Builder
	var results []string
	called := map[string]bool{}
	delegated := map[string]bool{}
	names := map[string]string{}
	n, returned := 0, 0
	for _, m := range req.Messages {
		text := contentText(m.Content)
		switch m.Role {
		case "system", "developer":
			all.WriteString(text + "\n")
		case "user":
			if strings.Contains(text, "<background-result") {
				// OpenCode reports each finished specialist as a user message.
				returned += strings.Count(text, "<background-result")
				results = append(results, digest(backgroundTag.ReplaceAllString(text, "")))
				continue
			}
			all.WriteString(text + "\n")
			user.WriteString(text + "\n")
		case "tool":
			if !strings.HasPrefix(text, "The subagent is working in the background") {
				results = append(results, "- "+names[m.AnswersID]+": "+digest(text))
			}
		}
		for _, c := range m.ToolCalls {
			n++
			called[c.Function.Name] = true
			names[c.ID] = strings.TrimPrefix(c.Function.Name, "tools_")
			var args struct {
				Agent string `json:"agent"`
			}
			_ = json.Unmarshal([]byte(c.Function.Arguments), &args)
			if args.Agent != "" {
				delegated[args.Agent] = true
			}
		}
	}
	if returned < len(delegated) {
		return "Waiting for the specialists.", nil
	}
	task := taskOf(user.String())
	call := func(name string, args map[string]any) toolCall {
		n++
		c := toolCall{ID: fmt.Sprintf("call_%d", n), Type: "function"}
		c.Function.Name = name
		b, _ := json.Marshal(args)
		c.Function.Arguments = string(b)
		return c
	}

	for _, t := range req.Tools {
		if t.Function.Name != "subagent" {
			continue
		}
		for _, stage := range stages(all.String()) {
			var calls []toolCall
			for _, id := range stage {
				if delegated[id] {
					continue
				}
				prompt := task
				if len(results) > 0 {
					prompt += "\n\nEarlier results:\n" + strings.Join(results, "\n")
				}
				c := call("subagent", map[string]any{"agent": id, "description": "Work on the task", "prompt": prompt})
				c.Index = len(calls)
				calls = append(calls, c)
			}
			if len(calls) > 0 {
				return "", calls
			}
		}
	}
	for _, t := range req.Tools {
		name := t.Function.Name
		if called[name] || !(strings.HasPrefix(name, "tools_") || name == "catalog_search") {
			continue
		}
		args, ok := fill(t, task, scopeOf(user.String()))
		if !ok {
			continue
		}
		return "", []toolCall{call(name, args)}
	}
	summary := Notice + " Task: " + clip(task, 300)
	if len(results) > 0 {
		summary += stepsMark + strings.Join(results, "\n")
	}
	if schema, ok := outputSchema(all.String()); ok {
		b, _ := json.Marshal(example(schema, summary))
		return string(b), nil
	}
	return summary, nil
}

// stages reads the builder's numbered plan, else runs every listed agent at once.
func stages(text string) [][]string {
	listed := map[string]bool{}
	var flat []string
	for _, m := range agentLine.FindAllStringSubmatch(text, -1) {
		if !listed[m[1]] {
			listed[m[1]] = true
			flat = append(flat, m[1])
		}
	}
	var out [][]string
	for _, m := range stageLine.FindAllStringSubmatch(text, -1) {
		var stage []string
		for _, id := range strings.Split(m[1], " and ") {
			if listed[id] {
				stage = append(stage, id)
			}
		}
		if len(stage) > 0 {
			out = append(out, stage)
		}
	}
	return append(out, flat)
}

// fill builds arguments from the task text. A required field the task does not
// mention means the tool is skipped rather than called with a made-up value.
func fill(t tool, task, scope string) (map[string]any, bool) {
	args := map[string]any{}
	first := func(re *regexp.Regexp, group int) string {
		if m := re.FindStringSubmatch(urlRef.ReplaceAllString(task, " ")); m != nil {
			return m[group]
		}
		return ""
	}
	for _, key := range t.Function.Parameters.Required {
		var value any
		switch key {
		case "query":
			value = clip(task, 120)
		case "owner":
			value = first(repoRef, 1)
		case "repo":
			value = first(repoRef, 2)
		case "project":
			value = strings.Trim(first(repoRef, 1)+"/"+first(repoRef, 2), "/")
		case "organization":
			value = first(orgRef, 1)
		case "team":
			value = first(teamRef, 1)
		case "url":
			value = urlRef.FindString(task)
		case "number":
			number, err := strconv.Atoi(first(numberRef, 1))
			if err != nil {
				return nil, false
			}
			value = number
		case "scope":
			value = scope
		case "title":
			value = "Demo: " + clip(task, 80)
		case "body":
			value = Notice + " Requested task: " + clip(task, 300)
		}
		if value == nil || value == "" {
			return nil, false
		}
		args[key] = value
	}
	if _, ok := t.Function.Parameters.Properties["limit"]; ok {
		args["limit"] = 5
	}
	return args, true
}

const stepsMark = "\n\nWhat the steps returned:\n"

// digest turns a tool's JSON or a specialist's report into a line a person can read.
func digest(text string) string {
	text = strings.TrimSpace(text)
	var value any
	if json.Unmarshal([]byte(text), &value) != nil {
		return clip(text, 300)
	}
	if m, ok := value.(map[string]any); ok {
		if failure, ok := m["error"].(map[string]any); ok {
			if message, ok := failure["message"].(string); ok {
				return "failed: " + clip(message, 200)
			}
		}
	}
	if m, ok := value.(map[string]any); ok && len(m) == 1 {
		for _, v := range m {
			if report, ok := v.(string); ok {
				if _, steps, found := strings.Cut(report, stepsMark); found {
					return clip(steps, 600)
				}
				return clip(report, 600)
			}
		}
	}
	var found []string
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for _, key := range []string{"title", "name", "url"} {
				if s, ok := v[key].(string); ok && s != "" {
					found = append(found, clip(s, 100))
				}
			}
			for _, key := range slices.Sorted(maps.Keys(v)) {
				walk(v[key])
			}
		}
	}
	walk(value)
	if len(found) == 0 && strings.Contains(text, "[]") {
		return "nothing found"
	}
	if len(found) == 0 {
		return clip(text, 160)
	}
	return strings.Join(found[:min(len(found), 4)], ", ")
}

// scopeOf is the repository scope a GitHub rule or automation puts in the input.
func scopeOf(user string) string {
	var in struct {
		Scope string `json:"scope"`
	}
	if m := inputLine.FindStringSubmatch(user); m != nil {
		_ = json.Unmarshal([]byte(m[1]), &in)
	}
	return in.Scope
}

func taskOf(user string) string {
	if m := inputLine.FindStringSubmatch(user); m != nil {
		var in map[string]any
		if json.Unmarshal([]byte(m[1]), &in) == nil {
			for _, key := range []string{"task", "question"} {
				if task, ok := in[key].(string); ok {
					return task
				}
			}
		}
		return m[1]
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(strings.SplitN(user, "\n\nEarlier results:", 2)[0]), "You are a subagent spawned by another session."))
}

const schemaMark = "matching this output schema, no other text: "

func outputSchema(text string) (map[string]any, bool) {
	i := strings.LastIndex(text, schemaMark)
	if i < 0 {
		return nil, false
	}
	var schema map[string]any
	if json.NewDecoder(strings.NewReader(text[i+len(schemaMark):])).Decode(&schema) != nil {
		return nil, false
	}
	return schema, true
}

func example(schema map[string]any, text string) any {
	if options, ok := schema["enum"].([]any); ok && len(options) > 0 {
		return options[0]
	}
	switch schema["type"] {
	case "string":
		return text
	case "array":
		return []any{}
	case "integer", "number":
		return 0
	case "boolean":
		return false
	}
	out := map[string]any{}
	props, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]any)
	for _, key := range required {
		name, _ := key.(string)
		child, _ := props[name].(map[string]any)
		out[name] = example(child, text)
	}
	return out
}

// contentText accepts both a plain string and a list of text parts.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
