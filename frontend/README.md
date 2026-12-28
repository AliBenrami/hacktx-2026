# NMC³ console

The Next.js client. It calls the business API through `/api/*` and the agent service through `/agent-api/*`; both are proxied to `BACKEND_URL` (default `http://localhost:8000`).

```bash
npm install
npm run dev        # http://localhost:3000
```

Start the services with `./script/dev.sh` from the repository root, which starts this client too.

| Route | What it does |
| --- | --- |
| `/dashboard` | Every run you may see, and the ones waiting for your approval |
| `/live-run/[id]` | One run: graph, timeline, limits, approvals, result |
| `/agents`, `/agents/new` | Published agents, templates, and the visual builder |
| `/tools` | Connect accounts, test them, disconnect them |
| `/threads` | Chat with the workspace agent |
| `/automations` | Run an agent on a schedule |
| `/requests`, `/requests/[id]` | Ask for an agent, specify it, approve it, hand it over |
| `/settings` | Your organization, teams and people |

- `src/components/` holds one folder per area, each component beside its `*.module.css`. Shared tokens and primitives (`btn`, `input`) are in `src/app/globals.css`. There is no CSS framework.
- `src/lib/packs.ts` reads tools and models from the agent service. Do not list either in the client.
- `src/lib/builder.ts` turns the canvas into published definitions, and back. Templates live there.
- `src/lib/requests.ts` decides which request actions each role sees. The API enforces the same rules.

Checks: `npm run lint`, `npx tsc --noEmit`, `npm run build`. Stop `npm run dev` before building; both write `.next`.
