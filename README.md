# hacktx-2026

NMC3 is the internal agent console for NMC2. People connect their accounts, build a team of agents on a canvas, run it, and approve anything it wants to write. Colleagues can also request an agent and follow it through specification, approval and handover.

Try it without a model key or any account:

1. `./script/dev.sh`, then sign in at `http://localhost:3000/sign-in` as `bao.ai@nmc2.test` with `local-demo-pass`.
2. Under **Agents**, open a template and choose **Publish**.
3. Start it from the dashboard and watch the run.

Runs use a scripted demo model by default. It is not AI and says so in every answer, but the tools, approvals and limits are real. Connect GitHub under **Tools** and the issue triage template reads the real issue, then asks you before it comments. Pick a real model per run or per step, or set `OPENCODE_MODEL`.

| Folder | What |
| --- | --- |
| `frontend/` | Next.js client |
| `cmd/` and `internal/` | Go API and worker |
| `agents/` | Agent service: runs, tool packs, definitions, threads |
| `ml/` | Notebooks and training scripts, separate from this service |
| `supabase/` | SQL migrations |
| `docs/` | Architecture and the record of the replaced FastAPI behavior |

## Quick start

Requires Node 22+, Go 1.23+, `psql`, and [OpenCode](https://opencode.ai).

```bash
./script/setup.sh
cp .env.example .env
```

For a local Postgres without the Supabase CLI, create a database and set `DATABASE_URL`. With `ENVIRONMENT=local`, the API applies `supabase/bootstrap_local.sql` and `supabase/migrations` on startup and seeds these employees:

- `ada.hardware@nmc2.test`
- `bao.ai@nmc2.test`
- `cam.review@nmc2.test`
- `ali-analytics@nmc2.test`

The local password is `local-demo-pass`. `ALLOW_LOCAL_AUTH=true` works only when `ENVIRONMENT` is `local` or `test`. Production refuses that flag, a missing issuer/audience/JWKS URL, the secret `dev-only-change-me`, and a development issuer.

```bash
./script/dev.sh
```

Docker runs the web app, API, OpenCode agent bridge, Postgres, and a private S3-compatible Silo bucket for thread attachments:

```bash
docker compose up --build
```

Personal tool integrations read their OAuth client IDs and secrets from the ignored `agents/.env` file. Docker Compose 2.24+ loads that file when it exists; `./script/dev.sh` loads it as well. After copying or changing the file, recreate the Docker agent with `docker compose up -d --force-recreate agent`, or restart the local development script. The Tools page enables each sign-in button only when the running agent has both credentials for that provider.

The site is `http://localhost:3010`. The console signs in through Supabase at `/sign-in`. The demo employees `ada.hardware@nmc2.test`, `bao.ai@nmc2.test`, and `cam.review@nmc2.test` use `local-demo-pass`. Postgres is on `127.0.0.1:54330`; Silo's S3 endpoint and admin console are on `127.0.0.1:9000` and `127.0.0.1:9001`. The root `.env` is ignored and contains local Docker settings. Its `PROJECT_ROOT` and `NMC3_WORKDIR` must be absolute host paths; the agent container mounts the repository at that same path so the host OpenCode service can read the agent config and workspace. Start OpenCode with `opencode serve --service --hostname 0.0.0.0 --port 49374` so the container can reach it. `OPENCODE_SERVICE_PASSWORD` is set from the host OpenCode registration file when available. The default model is the scripted demo, `demo/scripted`; set `OPENCODE_MODEL` to a model your OpenCode service lists for real answers. Thread history and tool snapshots are indexed in Postgres; uploaded files are stored in the private S3 bucket and read from there when building the agent prompt. Text, PDF, images, and common Office files can be analyzed, subject to model input support.

The business API listens on `:8000`, the agent API on `127.0.0.1:8080`, and Next.js on `:3000`. `/` is the console. Its `/agent-api` calls go to the business API, which checks the employee token and then calls `agents/cmd/nmc3-agent`. A CLI uses that same token: `curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8000/agent-api/agents`. The agent process executes through the local OpenCode service. `./script/dev.sh` creates the separate `hacktx_nmc3_agent` database, applies `agents/db/migrations`, and starts OpenCode when it is not already running. `/sign-in`, `/org`, and `/requests` stay on the business API. `GET /api/health` stays available.

`AGENT_EXECUTION_MODE=dummy` applies only to the business API's own `/v1/agent-runs`. Console runs go to the agent service. A failed model call fails the run; it is never replaced with scripted output.

## Verification boundary

Auth token checks were exercised with a local JWKS fixture. Session refresh against a hosted Supabase project was not run. Thread attachment bytes use the configured private S3-compatible bucket; database access is scoped to the authenticated principal and tenant. Hosted S3-compatible storage permissions and Supabase Auth were not exercised here.

`ml/` is unchanged and is not part of the API.

See [docs/architecture.md](docs/architecture.md), [docs/completeness.md](docs/completeness.md) for what works and what does not, and [docs/connected-accounts.md](docs/connected-accounts.md) for each connector.
