package demomodel

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDigestReadsLikeText(t *testing.T) {
	for in, want := range map[string]string{
		`{"issues":[{"title":"Cart fails","url":"https://x/1"}]}`:                                    "Cart fails, https://x/1",
		`{"result":"` + Notice + ` Task: t` + strings.ReplaceAll(stepsMark, "\n", `\n`) + `- a: b"}`: "- a: b",
		`{"content":[],"error":{"type":"tool.execution","message":"slack is not connected."}}`:       "failed: slack is not connected.",
		`{"results":[],"total":0}`: "nothing found",
		`permission rejected`:      "permission rejected",
	} {
		if got := digest(in); got != want {
			t.Errorf("digest(%s) = %q, want %q", in, got, want)
		}
	}
}

// The builder writes the plan; the script has to follow its stages in order.
func TestStagesRunInOrder(t *testing.T) {
	plan := "- agent team-a\n- agent team-b\n- agent team-c\n1. team-a and team-b (in parallel)\n2. team-c\n"
	req := request{Messages: []message{{Role: "system", Content: mustJSON(plan)}, {Role: "user", Content: mustJSON(`Input (JSON): {"task":"go"}`)}}}
	var sub tool
	sub.Function.Name = "subagent"
	req.Tools = []tool{sub}
	_, calls := decide(req)
	if len(calls) != 2 {
		t.Fatalf("first stage %v", calls)
	}
	req.Messages = append(req.Messages, message{Role: "assistant", ToolCalls: calls})
	if text, calls := decide(req); len(calls) != 0 || !strings.Contains(text, "Waiting") {
		t.Fatalf("started stage 2 early: %q %v", text, calls)
	}
	report := mustJSON("<background-result>one</background-result>")
	req.Messages = append(req.Messages, message{Role: "user", Content: report}, message{Role: "user", Content: report})
	if _, calls := decide(req); len(calls) != 1 || !strings.Contains(calls[0].Function.Arguments, "team-c") {
		t.Fatalf("second stage %v", calls)
	}
}

func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
