# Project completeness

What the code does and does not do. The requirements are in [chatgpt-docs](../chatgpt-docs/README.md); those documents are the backlog, not a status report.

## Two planes

| Plane | Entry | Persistence | Execution |
| --- | --- | --- | --- |
| Business lifecycle | `cmd/api` → `internal/productapi` | Schema `app` in `supabase/migrations`, plus business `nmc3` runs and jobs | Scripted dummy adapter in `internal/agents/runtime`, reached only by API clients and the journey test |
| Agent console | `agents/cmd/nmc3-agent`, through `/agent-api/*` | Separate database, also schema `nmc3`, from `agents/db/migrations` | OpenCode, driven by `agents/internal/opencode` |

Both databases use a schema named `nmc3` with different `runs` tables. Pointing either process at the other URL fails in confusing ways rather than at startup.

## What works

**Building and running agents.** The builder publishes a team (a lead and its specialists) at one version. A run loads exactly that version from the registry, gives each agent only its allowed tools and delegates, and stops at its limits: tool calls, tokens, cost and time count the whole team, delegations and turns count the lead, and each specialist has its own turn limit. A specialist cannot start another agent. Republishing after a change bumps the version; published versions never change.

**Connected tools.** GitHub, Linear, GitLab, Sentry, Tavily web search, Google Drive, Notion and Slack connect per employee. Reading public web pages needs no account. See [connected-accounts.md](connected-accounts.md).

**Approvals.** Tools that write (GitHub and Linear issues and comments) hold the run until a person approves the exact text. Only the person who started the run, or an administrator, can decide. Rejecting fails that call and nothing is sent. A run waits at most 30 minutes.

**Demo model.** With `OPENCODE_MODEL=demo/scripted`, the default, no AI is used: a script picks the tools and every answer says so. OpenCode, tools, approvals, delegation and limits are real. Runs and builder steps can pick any other model the OpenCode service lists; a model picked for a run applies to the whole team.

**Requests.** Ada (`requester`) asks, Bao (`ai_engineer`) triages, specifies and builds, Cam (`release_approver`) approves and publishes. Each person sees only the actions their role allows, and nobody can approve their own specification. "Build this agent" opens the builder with the specification filled in. A material edit withdraws earlier approvals and checks. `TestEmployeeJourney` in `internal/productapi/flow_test.go` proves the state machine.

**Automations and threads.** Schedules start published agents through the same private endpoint as manual runs. A start that OpenCode refuses is retried; a run that fails after it started is not. In threads, shell commands and edits are limited to administrators and operators, and ask each time.

The local password is `local-demo-pass`. `team_lead`, `hardware_owner`, `security_reviewer`, `budget_owner`, `operator` and `auditor` exist in the schema and nobody is seeded into them.

## What does not

- A run does not record the request it was made for, and publishing a release does not check that the agent was published in the registry.
- A release check is a person's pass or fail with evidence. Nothing executes the specification's checks.
- `max_concurrent_agents` is validated and shown, and is not a stop condition.
- A run in progress does not survive a restart of the agent process. Its history does. `agents/internal/durable` has a tested journal that nothing calls.
- `agents/internal/context` and `agents/internal/workflownode` are tested and not wired into the agent service. `agents/internal/extensions` serves an API that runs do not use.
- `agents/internal/policy` has an approval inbox API of its own. Run approvals do not use it.
- A new material revision does not withdraw a release that is already published.
- An approved budget or hardware request is a record. It does not limit runs.
- There are no webhooks, no CLI and no SDK. `curl` with the employee bearer token is the developer client.
- `ml/` is not used by either service.

## Operating it

- If `NMC3_INTERNAL_TOKEN` is empty, the agent process serves `/v1` with no caller check. Set it whenever the agent listens beyond localhost. Anyone holding it can act as any employee.
- When the agent store is Supabase it uses the service secret, so tenant isolation depends on the Go checks in front of it.
- Request documents go to `STORAGE_DIR` on disk; row-level security covers their database rows, not that directory.
- `20261024120000_app_baseline.sql` still defines workspace and project tables the API no longer uses. `db/migrations/001_init.sql` is a superseded stub; do not apply it.

CI (`.github/workflows/ci.yml`) runs both Go modules, the Postgres stores and the request journey, and builds the client. It does not run OpenCode, a model, or a real provider account. Hosted Supabase Auth and Storage have not been exercised.
