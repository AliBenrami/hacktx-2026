package opencode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/khangdoan514/hacktx-2026/agents/internal/contracts"
)

// progressEvery is how many budget polls pass between fuller looks at the run:
// specialists, approvals, and the saved snapshot the console draws from.
const progressEvery = 5

// approvalWait bounds how long a run is held open for a person.
var approvalWait = 30 * time.Minute

// childReport is a delegated agent's own session.
type childReport struct {
	session  Session
	messages []Message
	read     bool // messages could be fetched
}

// observation is one look at a run while it is in flight.
type observation struct {
	session  Session
	messages []Message
	children map[string]childReport
}

// observe reads the lead session. With children it also reads each
// specialist's session; one that cannot be read is left out.
func (c *Coordinator) observe(ctx context.Context, sessionID string, children bool) (observation, error) {
	session, err := c.client.GetSession(ctx, sessionID)
	if err != nil {
		return observation{}, err
	}
	messages, err := c.client.Messages(ctx, sessionID)
	if err != nil {
		return observation{session: session}, err
	}
	seen := observation{session: session, messages: messages, children: map[string]childReport{}}
	if !children {
		return seen, nil
	}
	for _, id := range childSessions(messages) {
		child, err := c.client.GetSession(ctx, id)
		if err != nil {
			continue
		}
		// The session alone still shows the model, tokens and cost.
		childMessages, err := c.client.Messages(ctx, id)
		seen.children[id] = childReport{session: child, messages: childMessages, read: err == nil}
	}
	return seen, nil
}

// stopStep bounds each request made while stopping a team, so one slow answer
// cannot use up the time needed to stop the others.
var stopStep = 3 * time.Second

// stopTeam interrupts the lead, then every specialist it launched. Specialists
// run in their own sessions, and one may have started after the last look, so
// OpenCode is asked for them once the lead can no longer add to the list.
// Whatever fails is tried again.
func (c *Coordinator) stopTeam(sessionID string, known []string) {
	team := append([]string{sessionID}, known...)
	stopped := map[string]bool{}
	stopAll := func() {
		for _, id := range team {
			if stopped[id] {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), stopStep)
			err := c.client.Interrupt(ctx, id)
			cancel()
			if stopped[id] = err == nil; err != nil {
				log.Printf("NMC3 could not stop session %s: %v", id, err)
			}
		}
	}
	complete := false // the list is final once the lead has stopped
	for try := range 3 {
		if try > 0 {
			time.Sleep(budgetPollInterval)
		}
		stopAll()
		if !complete {
			ctx, cancel := context.WithTimeout(context.Background(), stopStep)
			children, err := c.client.Children(ctx, sessionID)
			cancel()
			if err != nil {
				log.Printf("NMC3 could not list the specialists of %s: %v", sessionID, err)
			}
			for _, id := range children {
				if !listed(team, id) {
					team = append(team, id)
				}
			}
			complete = err == nil && stopped[sessionID]
			stopAll()
		}
		done := complete
		for _, id := range team {
			done = done && stopped[id]
		}
		if done {
			return
		}
	}
}

// unread reports whether some specialist's transcript is missing.
func (o observation) unread() bool {
	for _, id := range childSessions(o.messages) {
		if !o.children[id].read {
			return true
		}
	}
	return false
}

func childSessions(messages []Message) []string {
	var ids []string
	for _, message := range messages {
		for _, part := range message.Content {
			if part.Type == "tool" && part.Name == "subagent" {
				if id := childSessionID(part.State); id != "" && !listed(ids, id) {
					ids = append(ids, id)
				}
			}
		}
	}
	return ids
}

// settled reports whether an idle lead session is really finished. OpenCode
// runs subagents in the background: the lead goes idle after launching them
// and wakes when each reports back, so it is done only once every launched
// specialist has reported and the lead has gone idle again after that.
func settled(messages []Message) bool {
	waiting := map[string]bool{}
	for i := len(messages) - 1; i >= 0; i-- { // newest-first from OpenCode
		message := messages[i]
		for _, part := range message.Content {
			if part.Type != "tool" || part.Name != "subagent" {
				continue
			}
			meta, _ := part.State["metadata"].(map[string]any)
			if status, _ := meta["status"].(string); status == "running" {
				waiting[childSessionID(part.State)] = true
			}
		}
		if source, _ := message.Metadata["source"].(string); source == "subagent" {
			child, _ := message.Metadata["childID"].(string)
			delete(waiting, child)
			// The report wakes the lead, so an idle marker must follow it.
			waiting["lead"] = true
		}
		if message.Type == "idle" {
			delete(waiting, "lead")
		}
	}
	return len(waiting) == 0
}

// collect waits for the run, enforcing the submitted limits while it goes. It
// saves progress as it happens and holds the clock while a person decides on a
// tool call. The transcript is then mapped only through the last in-budget
// action: a later tool call is not recorded and a later delegation does not
// create a child.
func (c *Coordinator) collect(ctx context.Context, run contracts.Run, definition contracts.AgentDefinition, root *contracts.AgentInvocation, limits contracts.Limits, entry *inflightRun) (json.RawMessage, contracts.Usage, []contracts.AgentInvocation, []contracts.ToolInvocation, error) {
	waitDone := make(chan error, 1)
	go func() { waitDone <- c.client.Wait(ctx, run.OpenCodeSessionID) }()
	ticker := time.NewTicker(budgetPollInterval)
	defer ticker.Stop()

	var stop *contracts.RunError
	var waitErr, readErr error
	var active, held time.Duration
	last := time.Now()
	idle := false
	saved := ""
	unreadable := 0
	var known []string
wait:
	for tick := 0; ; tick++ {
		select {
		case <-ctx.Done():
			stop = &contracts.RunError{Code: contracts.ErrInternal, Message: "the run was cancelled"}
			break wait
		case waitErr = <-waitDone:
			if ctx.Err() != nil { // a cancel also ends the wait, with an error
				stop = &contracts.RunError{Code: contracts.ErrInternal, Message: "the run was cancelled"}
				break wait
			}
			if waitErr != nil {
				break wait
			}
			idle = true
		case <-ticker.C:
		}
		elapsed := time.Since(last)
		last = time.Now()
		if c.waitingForApproval(entry) {
			if held += elapsed; held > approvalWait {
				stop = &contracts.RunError{Code: contracts.ErrTimeout, Message: "a tool call was not approved in time"}
				break wait
			}
		} else if active += elapsed; active > time.Duration(limits.TimeoutSeconds)*time.Second {
			stop = &contracts.RunError{Code: contracts.ErrTimeout, Message: "run deadline exceeded"}
			break wait
		}
		full := tick%progressEvery == progressEvery-1
		// A read failure leaves the wait in place; the next successful read or
		// the final mapping still enforces the same limits.
		seen, err := c.observe(ctx, run.OpenCodeSessionID, full)
		if err != nil {
			if unreadable++; idle && unreadable >= 5 {
				readErr = err
				break wait
			}
			continue
		}
		unreadable = 0
		known = childSessions(seen.messages)
		if stop = limitStop(limits, c.usageWith(seen), seen); stop != nil {
			break wait
		}
		if stop = modelStop(entry.model, seen); stop != nil {
			break wait
		}
		if idle && settled(seen.messages) {
			break wait
		}
		if full {
			c.trackApprovals(ctx, run, definition.ID, seen, entry)
			saved = c.saveProgress(run, definition, *root, limits, seen, saved)
		}
	}
	c.clearApprovals(entry)

	if stop != nil || waitErr != nil || readErr != nil {
		c.stopTeam(run.OpenCodeSessionID, known)
	}
	readCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if waitErr != nil && stop == nil {
		return nil, contracts.Usage{}, nil, nil, waitErr
	}
	seen, err := c.observe(readCtx, run.OpenCodeSessionID, true)
	for try := 0; try < 5 && stop == nil && err == nil && seen.unread(); try++ {
		time.Sleep(budgetPollInterval)
		seen, err = c.observe(readCtx, run.OpenCodeSessionID, true)
	}
	if err != nil {
		if stop != nil {
			return nil, usageFrom(seen.session), nil, nil, stop
		}
		return nil, usageFrom(seen.session), nil, nil, err
	}
	output, usage, invocations, tools, mapErr := c.mapSession(run, definition, root, limits, seen, true)
	// A limit observed while the session was still running wins over a later
	// non-success outcome from the interrupt. A budget error in the final
	// transcript names the cap that the recorded actions actually crossed.
	if re, ok := mapErr.(*contracts.RunError); ok && re.Code == contracts.ErrBudgetExceeded && (stop == nil || stop.Code == contracts.ErrBudgetExceeded) {
		return output, usage, invocations, tools, mapErr
	}
	if stop == nil && mapErr == nil {
		// The last calls may have come after the last look at the specialists.
		if stop = limitStop(limits, usage, seen); stop == nil {
			stop = modelStop(entry.model, seen)
		}
		if stop == nil && seen.unread() {
			stop = &contracts.RunError{Code: contracts.ErrInternal, Message: "a specialist's work could not be read, so the run's limits could not be checked"}
		}
	}
	if stop != nil {
		return output, usage, invocations, tools, stop
	}
	return output, usage, invocations, tools, mapErr
}

// usageWith adds what the specialists have used, when they were read.
func (c *Coordinator) usageWith(seen observation) contracts.Usage {
	usage := usageFrom(seen.session)
	for _, child := range seen.children {
		add := usageFrom(child.session)
		usage.InputTokens += add.InputTokens
		usage.OutputTokens += add.OutputTokens
		usage.CostUSD += add.CostUSD
	}
	return usage
}

// saveProgress stores what the run looks like now, so the console can draw it
// while it is still going. It returns a fingerprint and skips unchanged states.
func (c *Coordinator) saveProgress(run contracts.Run, definition contracts.AgentDefinition, root contracts.AgentInvocation, limits contracts.Limits, seen observation, saved string) string {
	_, usage, invocations, tools, _ := c.mapSession(run, definition, &root, limits, seen, false)
	run.Usage = usage
	run.Invocations = append([]contracts.AgentInvocation{root}, invocations...)
	run.ToolInvocations = tools
	b, err := json.Marshal(run)
	if err != nil {
		return saved
	}
	sum := sha256.Sum256(b)
	if mark := hex.EncodeToString(sum[:]); mark != saved {
		c.persist(run)
		return mark
	}
	return saved
}

func (c *Coordinator) waitingForApproval(entry *inflightRun) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(entry.approvals) > 0
}

func (c *Coordinator) clearApprovals(entry *inflightRun) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry.approvals = nil
}

// trackApprovals mirrors the tool calls OpenCode is holding for a decision.
func (c *Coordinator) trackApprovals(ctx context.Context, run contracts.Run, lead string, seen observation, entry *inflightRun) {
	agents := map[string]string{run.OpenCodeSessionID: lead}
	for _, message := range seen.messages {
		for _, part := range message.Content {
			if part.Type == "tool" && part.Name == "subagent" {
				agents[childSessionID(part.State)] = delegatedAgent(part.State)
			}
		}
	}
	current := map[string]contracts.RunApproval{}
	for _, session := range append([]string{run.OpenCodeSessionID}, childSessions(seen.messages)...) {
		requests, err := c.client.PermissionRequests(ctx, session)
		if err != nil {
			return // keep the last known list rather than dropping a decision
		}
		for _, request := range requests {
			current[request.ID] = contracts.RunApproval{
				ID: request.ID, RunID: run.ID, AgentID: agents[session], ToolID: canonicalToolID(request.Action),
				Input: request.Metadata.Input, RequestedAt: now(), SessionID: session,
			}
		}
	}
	var added []contracts.RunApproval
	c.mu.Lock()
	for id, item := range current {
		if entry.answered[id] {
			delete(current, id)
			continue
		}
		if have, ok := entry.approvals[id]; ok {
			current[id] = have
		} else {
			added = append(added, item)
		}
	}
	entry.approvals = current
	c.mu.Unlock()
	for _, item := range added {
		c.emit(run.ID, nil, "APPROVAL_REQUESTED", map[string]any{"tool_id": item.ToolID, "agent_id": item.AgentID})
	}
}

// Approvals lists the tool calls a run is holding for a person.
func (c *Coordinator) Approvals(runID string) []contracts.RunApproval {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []contracts.RunApproval{}
	if entry, ok := c.inflight[runID]; ok {
		for _, item := range entry.approvals {
			out = append(out, item)
		}
	}
	return out
}

// DecideApproval answers one held tool call and records who answered.
func (c *Coordinator) DecideApproval(ctx context.Context, runID, approvalID, actor string, approve bool) error {
	c.mu.Lock()
	entry, ok := c.inflight[runID]
	var item contracts.RunApproval
	if ok {
		item, ok = entry.approvals[approvalID]
		delete(entry.approvals, approvalID)
		if ok {
			entry.answered[approvalID] = true
		}
	}
	c.mu.Unlock()
	if !ok {
		return &contracts.RunError{Code: contracts.ErrNotFound, Message: "this approval is no longer waiting"}
	}
	decision, event := "reject", "APPROVAL_REJECTED"
	if approve {
		decision, event = "once", "APPROVAL_GRANTED"
	}
	if err := c.client.ReplyPermission(ctx, item.SessionID, approvalID, decision); err != nil {
		log.Printf("NMC3 run %s approval reply failed: %v", runID, err)
		c.mu.Lock()
		delete(entry.answered, approvalID)
		if entry.approvals != nil { // nil once the run is finishing
			entry.approvals[approvalID] = item
		}
		c.mu.Unlock()
		return &contracts.RunError{Code: contracts.ErrInternal, Message: "the decision could not be delivered; try again"}
	}
	c.emit(runID, nil, event, map[string]any{"tool_id": item.ToolID, "agent_id": item.AgentID, "decided_by": actor})
	return nil
}

func at(ms int64, fallback time.Time) time.Time {
	if ms <= 0 {
		return fallback
	}
	return time.UnixMilli(ms).UTC()
}

// stableID names a record after the OpenCode part it came from, so the record
// saved while a run is live is the same one saved when it ends.
func stableID(prefix string, parts ...string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%q", parts)))
	return prefix + hex.EncodeToString(sum[:16])
}

// callError explains a failed call. Text from the tool itself is written for
// the reader (for example which account to connect); anything else stays coded.
func callError(code contracts.ErrorCode, state map[string]any) *contracts.RunError {
	message := "tool call denied"
	if detail, _ := state["error"].(map[string]any); detail != nil {
		text, _ := detail["message"].(string)
		switch detail["type"] {
		case "tool.execution":
			if text != "" {
				message = clip(text, 300)
			}
		case "permission.rejected":
			code = contracts.ErrToolNotAllowed
		case "aborted":
			// OpenCode's wording for a permission request answered with "reject".
			if strings.Contains(text, "declined") {
				code, message = contracts.ErrApprovalRejected, "a person rejected this call"
			}
		}
	}
	return &contracts.RunError{Code: code, Message: message}
}

func clip(text string, max int) string {
	if runes := []rune(text); len(runes) > max {
		return string(runes[:max]) + "…"
	}
	return text
}

// mapSession turns the transcript into the run's record. With final set it also
// writes the event history; otherwise it is a read-only look at a live run.
func (c *Coordinator) mapSession(run contracts.Run, definition contracts.AgentDefinition, root *contracts.AgentInvocation, limits contracts.Limits, seen observation, final bool) (json.RawMessage, contracts.Usage, []contracts.AgentInvocation, []contracts.ToolInvocation, error) {
	emit := func(invocation *string, typ string, data any, when time.Time) {
		if final {
			c.emitAt(run.ID, invocation, typ, data, when)
		}
	}
	session, messages := seen.session, seen.messages
	usage := usageFrom(session)
	own := usage
	root.Usage = &own
	var invocations []contracts.AgentInvocation
	var tools []contracts.ToolInvocation
	launched := map[string]bool{}
	var lastText string
	turns, toolCalls, delegations := 0, 0, 0
	// The message list is newest-first; walk chronologically so progress
	// events stay ordered and the final text is the newest one.
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if message.Type != "assistant" {
			continue
		}
		turns++
		if turns > limits.MaxModelTurns {
			return nil, usage, invocations, tools, budgetError("model turn limit exceeded")
		}
		for _, part := range message.Content {
			switch part.Type {
			case "tool":
				if part.Name == "subagent" {
					delegations++
					if delegations > limits.MaxDelegations {
						return nil, usage, invocations, tools, budgetError("delegation limit exceeded")
					}
				} else {
					toolCalls++
					if toolCalls > limits.MaxToolCalls {
						return nil, usage, invocations, tools, budgetError("tool-call limit exceeded")
					}
				}
				call := toolRecord(run, session.ID, message, part, final)
				call.AgentInvocationID = root.ID
				emit(&root.ID, "TOOL_STARTED", map[string]any{"tool_id": call.ToolID}, call.StartedAt)
				ended := call.StartedAt
				if call.FinishedAt != nil {
					ended = *call.FinishedAt
				}
				if part.Name == "subagent" {
					agent := delegatedAgent(part.State)
					if !listed(definition.AllowedDelegates, agent) || !inProgress(part.State) || final {
						if code, denied := delegationDenial(definition, agent, part.State); denied {
							call.Error = &contracts.RunError{Code: code, Message: "delegation denied"}
							emit(&root.ID, "TOOL_FAILED", map[string]any{"tool_id": part.Name, "code": code, "agent_id": agent}, ended)
							tools = append(tools, call)
							break
						}
					}
					emit(&root.ID, "TOOL_SUCCEEDED", map[string]any{"tool_id": part.Name}, ended)
					tools = append(tools, call)
					childID := childSessionID(part.State)
					if childID != "" && launched[childID] {
						break // a follow-up to a specialist that is already recorded
					}
					launched[childID] = childID != ""
					child, childTools, childUsage := mapChild(run, definition.Version, root.ID, agent, call, seen.children, childID, final)
					usage.InputTokens += childUsage.InputTokens
					usage.OutputTokens += childUsage.OutputTokens
					usage.CostUSD += childUsage.CostUSD
					emit(&child.ID, "AGENT_STARTED", map[string]any{"depth": 1}, *child.StartedAt)
					for _, item := range childTools {
						done := item.StartedAt
						if item.FinishedAt != nil {
							done = *item.FinishedAt
						}
						if item.Error != nil {
							event := "TOOL_FAILED"
							if item.Error.Code == contracts.ErrDelegationDepthExceeded {
								event = "DELEGATION_REJECTED"
							}
							emit(&child.ID, event, map[string]any{"tool_id": item.ToolID, "code": item.Error.Code, "agent_id": agent}, done)
						} else {
							emit(&child.ID, "TOOL_SUCCEEDED", map[string]any{"tool_id": item.ToolID}, done)
						}
					}
					tools = append(tools, childTools...)
					invocations = append(invocations, child)
					done := *child.StartedAt
					if child.FinishedAt != nil {
						done = *child.FinishedAt
					}
					if child.Usage != nil {
						emit(&child.ID, "MODEL_SUCCEEDED", map[string]any{"action": "FINISH", "usage": child.Usage}, done)
					}
					if child.State == contracts.StateSucceeded {
						emit(&child.ID, "AGENT_SUCCEEDED", nil, done)
					} else {
						code := contracts.ErrInternal
						if child.Error != nil {
							code = child.Error.Code
						}
						emit(&child.ID, "AGENT_FAILED", map[string]any{"code": code}, done)
					}
					break
				}
				if inProgress(part.State) && !final && listed(definition.AllowedTools, call.ToolID) {
					tools = append(tools, call)
					break
				}
				if code, denied := toolDenial(definition, call.ToolID, part.State); denied {
					call.Error = callError(code, part.State)
					emit(&root.ID, "TOOL_FAILED", map[string]any{"tool_id": call.ToolID, "code": call.Error.Code}, ended)
				} else {
					emit(&root.ID, "TOOL_SUCCEEDED", map[string]any{"tool_id": call.ToolID}, ended)
				}
				tools = append(tools, call)
			case "text":
				if part.Text != "" {
					lastText = part.Text
				}
			}
		}
	}
	if stop := usageStop(limits, usage); stop != nil {
		return nil, usage, invocations, tools, stop
	}
	if session.Outcome != "" && session.Outcome != "succeeded" {
		message := "agent session ended as " + session.Outcome
		for _, item := range messages {
			if item.Error != nil && item.Error.Message != "" {
				message = item.Error.Message
			}
		}
		return nil, usage, invocations, tools, &contracts.RunError{Code: contracts.ErrInternal, Message: message}
	}
	extracted := extractFirstObject(lastText)
	if err := Validate(definition.OutputSchema, json.RawMessage(extracted)); err != nil {
		return nil, usage, invocations, tools, &contracts.RunError{Code: contracts.ErrOutputSchemaInvalid, Message: "agent output does not match schema: " + err.Error()}
	}
	return json.RawMessage(extracted), usage, invocations, tools, nil
}

func toolRecord(run contracts.Run, sessionID string, message Message, part Part, final bool) contracts.ToolInvocation {
	started := at(part.Time.Created, at(message.Time.Created, now()))
	record := contracts.ToolInvocation{
		ID:    stableID("tool-", run.ID, sessionID, message.ID, part.ID, part.Name),
		RunID: run.ID, ToolID: canonicalToolID(part.Name), ToolVersion: "opencode", StartedAt: started,
	}
	if part.ID == "" {
		record.ID = id("tool-")
	}
	if final || !inProgress(part.State) {
		finished := at(part.Time.Completed, now())
		if finished.Before(started) {
			finished = started
		}
		record.FinishedAt = &finished
	}
	return record
}

// mapChild records a delegated agent from its own session: its tool calls,
// usage, answer and outcome. When the session could not be read the delegation
// is recorded without that detail.
func mapChild(run contracts.Run, version, parentID, agent string, call contracts.ToolInvocation, children map[string]childReport, sessionID string, final bool) (contracts.AgentInvocation, []contracts.ToolInvocation, contracts.Usage) {
	started := call.StartedAt
	child := contracts.AgentInvocation{
		ID: stableID("inv-", call.ID), RunID: run.ID, ParentID: &parentID, AgentID: agent, AgentVersion: version,
		Depth: 1, State: contracts.StateSucceeded, Input: json.RawMessage(`{}`), StartedAt: &started, FinishedAt: call.FinishedAt,
	}
	report, ok := children[sessionID]
	if !ok {
		if !final {
			child.State, child.FinishedAt = contracts.StateRunning, nil
		}
		return child, nil, contracts.Usage{}
	}
	usage := usageFrom(report.session)
	child.Usage = &usage
	var tools []contracts.ToolInvocation
	var lastText, failure string
	var ended int64
	for i := len(report.messages) - 1; i >= 0; i-- { // newest-first from OpenCode
		message := report.messages[i]
		if message.Type == "idle" {
			ended = message.Time.Created
		}
		if message.Error != nil {
			failure = message.Error.Message
		}
		if message.Type != "assistant" {
			continue
		}
		for _, part := range message.Content {
			switch part.Type {
			case "text":
				if part.Text != "" {
					lastText = part.Text
				}
			case "tool":
				item := toolRecord(run, sessionID, message, part, final)
				item.AgentInvocationID = child.ID
				if status, _ := part.State["status"].(string); status == "error" {
					code := contracts.ErrInternal
					// Specialists sit at depth 1 and cannot delegate further.
					if part.Name == "subagent" {
						code = contracts.ErrDelegationDepthExceeded
						item.Error = &contracts.RunError{Code: code, Message: "delegation denied"}
					} else {
						item.Error = callError(code, part.State)
					}
				}
				tools = append(tools, item)
			}
		}
	}
	if extracted := extractFirstObject(lastText); json.Valid([]byte(extracted)) {
		child.Output = json.RawMessage(extracted)
	}
	finished := at(ended, now())
	switch report.session.Outcome {
	case "succeeded":
		child.FinishedAt = &finished
	case "":
		child.State, child.FinishedAt = contracts.StateRunning, nil
		if final {
			// The run ended before this specialist did.
			child.State, child.FinishedAt = contracts.StateCancelled, &finished
		}
	default:
		child.State, child.FinishedAt = contracts.StateFailed, &finished
		if failure == "" {
			failure = "agent session ended as " + report.session.Outcome
		}
		child.Error = &contracts.RunError{Code: contracts.ErrInternal, Message: clip(failure, 300)}
		if last := len(tools) - 1; last >= 0 && tools[last].Error != nil && tools[last].Error.Code == contracts.ErrApprovalRejected {
			child.Error = tools[last].Error // rejecting a call ends the specialist's session
		}
	}
	return child, tools, usage
}
