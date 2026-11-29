# Admin Backend Guide

PlumeBot ships an admin web console: manage group config, multiple agents & personas, LLM model pool, IM platform credentials, group profiles, jargon and member facts from the browser, read-only views of runtime state and conversation history, plus log search. A full HTTP API is exposed for scripts and further development.

## 1. Overview

- **Listen**: loopback `127.0.0.1` by default — not exposed to the LAN; `admin.enabled: false` turns it off (only the `/ping` liveness probe remains);
- **Port**: `9321` by default, auto-incremented when occupied (scanning up to 10024); the actual port is printed in the startup log;
- **Auth**: JWT (HS256) bearer tokens; the `admin_user` table is the sole source of accounts (config carries no credentials);
- **First admin**: while `admin_user` is empty, the first visitor registers the single admin account; afterwards registration is closed (4031);
- **Frontend**: static assets built from `web/` (Vue 3 + Vite) and dynamically served by the backend from the `web` directory on disk (or `admin.web_dir` / `web/dist`).

## 2. Quick start

```bash
# 1. Start the bot (admin.enabled defaults to true)
./bot.exe

# 2. Open a browser (use the actual port from the startup log)
#    http://127.0.0.1:9321/

# 3. First visit: register the first admin account → log in
```

## 3. Frontend pages

| Tab | What it does |
|-----|--------------|
| Group config | list configured groups; per-group edit of trigger mode / state-rule params / group-management switch; delete a config row (back to global fallback) |
| Agents & Persona | agent card matrix (active/restart-pending badges, create/activate/delete) + four-part editor (system prompt, model & inference budgets, AI tool toggles, platform binding) |
| Models & Platforms | CRUD for the LLM model endpoint pool (masked secrets & ENV override badges), global timeout & vector recall settings, and `OneBot (NapCat)` / `QQ Official Bot` connection credentials |
| Group profile | per-group culture / topics / active hours / rules / atmosphere; delete restores "no profile" |
| Jargon review | list per-group pending / confirmed; confirm / delete / add (defaults to confirmed, injecting into the prompt immediately) |
| Member facts | view / add / delete facts by `group_id + user_id` (fix what the agent got wrong) |
| Runtime state | read-only energy / cooldown / consecutive counts per session (**read-only, no write endpoint**) |
| Conversation history | active-session dropdown; window messages as bubbles plus an "earlier summaries" block (the compressed history), read-only |
| Logs | search by `level × time range × trace_id` with paging (multi-file scan, pricier than config reads: the level toggles only re-render cached results, "load more" appends by offset) |
| System update | inspect current version/platform, trigger manual **graceful restart**, check strictly newer releases, and run verified in-place updates with progress polling and automatic reconnect |

## 4. HTTP API reference

- **Prefix**: `/api/v1`; everything except `register` / `login` / `status`, `/ping` and `/` requires `Authorization: Bearer <token>`;
- **Response envelope**:

```json
// success
{ "code": 0, "message": "ok", "data": { ... } }
// failure
{ "code": 4001, "message": "中文错误说明", "data": null }
```

- **Business codes**: `0` ok; `4001` bad param; `4011` unauthenticated / bad credentials; `4031` forbidden; `4041` not found; `4091` conflict; `5000` internal;
- **Rate limiting**: the whole `/api/v1` group uses a per-IP token bucket (10/s, burst 30); `register` / `login` stack a tighter 2/s, burst 10;
- **Write responses** return the updated resource (`data` is the newest state); deletes return `{"code":0}`, and a missing target is `4041`.

### Auth

| Method | Path | Notes |
|--------|------|-------|
| POST | `/api/v1/auth/register` | first-admin registration (no auth): only allowed while `admin_user` is empty; on success issues a token; existing admin → 4031; username conflict → 4091 |
| POST | `/api/v1/auth/login` | login; bcrypt check; unified failure message 4011 (does not disclose whether the user exists) |
| GET | `/api/v1/auth/status` | no auth: whether an admin exists (the frontend picks register vs. login accordingly) |
| PUT | `/api/v1/auth/password` | change password: verify the old one, then update the hash |
| GET | `/api/v1/auth/me` | the current logged-in user (for refresh checks) |

### Group config

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/groups/configs` | all configured groups (including auto-created rows) |
| GET | `/api/v1/groups/:group_id/config` | single group config; unconfigured → 200 with zero fields + `configured:false` |
| PUT | `/api/v1/groups/:group_id/config` | full-row upsert (idempotent); 0/empty columns = fall back to global; `configured` becomes true |
| DELETE | `/api/v1/groups/:group_id/config` | delete the row → back to global fallback (**not persistent**, see §5) |

Validation (fail-fast): `mode` is `mention` / `auto` only; `group_mgmt_enabled` is 0/1 only; numeric params `≥0`; `quiet_hours_*` strictly `"HH:MM"` (equal values = disabled empty window).

### Persona

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/personas` | all agent templates |
| GET | `/api/v1/personas/:agent` | single; missing → 4041 |
| PUT | `/api/v1/personas/:agent` | upsert; **takes effect immediately (from the next message)** |

Validation: `name` trimmed (may be empty); `system_prompt` non-empty with a length cap (≤ 20000).

### Group profile

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/groups/:group_id/profile` | single profile; none → zero values + `configured:false` (profiles are not auto-created, so this state persists) |
| PUT | `/api/v1/groups/:group_id/profile` | upsert `{culture, topics[], active_hours, rules[], atmosphere[]}`; invalidates the memory cache afterwards |
| DELETE | `/api/v1/groups/:group_id/profile` | delete (missing → 4041), cache invalidated too |

> Key point: group profiles go through an in-memory cache, so an admin write must invalidate it (`InvalidateGroupProfile`) or prompts keep reading the stale profile — `service/admin` does this automatically, nothing for you to do.

### Jargon (text always in the request body to avoid URL escaping)

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/groups/:group_id/jargons?status=all\|pending\|confirmed` | list per group; default `all` |
| POST | `/api/v1/groups/:group_id/jargons` | add (defaults to `confirmed` — an admin-approved term is injected into the prompt immediately) |
| DELETE | `/api/v1/groups/:group_id/jargons` | delete; undo a wrong learning / confirmation (missing → 4041) |
| POST | `/api/v1/groups/:group_id/jargons/confirm` | review pending → confirmed (injected from the next message) |

The POST / DELETE / confirm request bodies are all `{"jargon": "..."}`.

### Member facts

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/member-facts?group_id=&user_id=` | list facts; empty `group_id` = private-chat case |
| POST | `/api/v1/member-facts` | add / correct a fact (the usual writer is still the agent's `store_fact`) |
| DELETE | `/api/v1/member-facts?group_id=&user_id=&fact=` | delete one entry (the main fix path when the agent misremembered) |

Validation: `user_id`, `fact` non-empty; `fact` length cap (≤ 500).

### Sessions (read-only)

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/sessions` | active-session dropdown `[{key, count, last_ts, last_render}]` |
| GET | `/api/v1/sessions/:session_key/window` | window messages (chronological) + summary hot chain `{items, summaries}` |
| GET | `/api/v1/sessions/:session_key/state` | read-only runtime state (energy/cooldown/consecutive); no such session → 4041 |

- `session_key`: group = the group number, private = `private:<QQ>` (URL-encoded);
- `window` for an unknown session returns an empty array (not 404); summaries are a display form of "the history compressed before the window" (first- and second-level compression are not distinguished).

### Logs

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/logs` | paged search `{items:[{ts,level,message,trace_id,fields}], has_more}` |

Params: `levels` (csv: info,warn,error,fatal,debug; all by default; `error` and `fatal` are queried independently), `trace_id` (exact match), `begin`/`end` (RFC3339), `limit`/`offset` (default 200/0, cap 1000). Invalid params always return 400.

### System update & restart

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/system/version` | current version, commit, build time, `os`/`arch`, update capability & disable reason |
| GET | `/api/v1/system/releases?refresh=false` | check available upgrades (5-minute cache by default, `refresh=true` bypasses; only strictly newer same-platform releases) |
| POST | `/api/v1/system/update` | body `{"tag":"v0.2.0"}`, starts async update & restart (disabled/`dev` → 4031, invalid/non-upgrade → 4001, concurrent conflict → 4091) |
| GET | `/api/v1/system/update/status` | poll current update stage, downloaded/total bytes and progress percent |
| POST | `/api/v1/system/restart` | trigger graceful restart (empty body or `{}`; mutually exclusive with in-progress updates → 4091; logs audit and restarts after ~500ms) |

### Platform configs & bindings

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/platforms/configs` | list connection config views for supported platforms (`onebot` / `qqbot`); secrets return `*_set` + masked value only, with `env_overridden`, `ready`, `missing_fields` |
| GET | `/api/v1/platforms/configs/:platform` | get single platform connection config (invalid platform → 4001) |
| PUT | `/api/v1/platforms/configs/:platform` | update platform connection config; blank secret preserves existing DB secret, `clear_*=true` clears it; returns `{ config, restart_required }` |
| GET | `/api/v1/agent-platforms` | list all agent-platform bindings, supported platforms, and `platform_readiness` |
| GET | `/api/v1/agent-platforms/:agent` | get single agent platform binding; missing → 4041 |
| PUT | `/api/v1/agent-platforms/:agent` | update/create agent platform binding; cross-platform change clears pending `plugin_schedules` and returns `{ ..., cleared_schedules, restart_required }` |

### LLM models & global settings

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/llm/models` | list all model endpoint views (secrets return `api_key_set`, `api_key_masked`, and `env_overridden` only, never plaintext) |
| POST | `/api/v1/llm/models` | create a model endpoint (validates non-empty `name`/`model` and supported `provider`; duplicate name → 4091) |
| PUT | `/api/v1/llm/models/:name` | update a model endpoint; blank `api_key` preserves existing secret, `clear_api_key=true` clears it; hot-reloads active agent if referenced and rolls back on failure; returns `{ model, reloaded, restart_required }` |
| DELETE | `/api/v1/llm/models/:name` | delete a model endpoint; returns 4091 if referenced by any agent or global `embedding_model` |
| GET | `/api/v1/llm/settings` | get global LLM/vector settings (`timeout_seconds`, `embedding_model`, `recall_min_similarity`) and registered `available_tools` |
| PUT | `/api/v1/llm/settings` | update global settings; changing only `timeout_seconds` hot-reloads active agent, changing `embedding_model` or `recall_min_similarity` returns `restart_required: true` |

### Agent management

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/v1/agents` | single `LEFT JOIN` aggregate query returning all agents plus `active_agent`, `runtime_platform`, and `restart_pending` |
| GET | `/api/v1/agents/:name` | get single aggregated agent profile; missing → 4041 |
| POST | `/api/v1/agents` | create a new agent (single transaction writing `agents` + `persona` + `agent_platform`) |
| PUT | `/api/v1/agents/:name` | update agent config, persona, and platform binding in one call; same-platform edits to the active agent hot-reload immediately (rolling back on error), cross-platform edits clear pending schedules and return `restart_required: true` |
| PUT | `/api/v1/agents/:name/activate` | switch the globally unique active agent; same-platform switches hot-reload (`reloaded: true`), cross-platform switches clear pending `plugin_schedules` and return `restart_required: true` |
| DELETE | `/api/v1/agents/:name` | delete a non-active agent; deleting the currently active agent returns 4091 |

## 5. How changes take effect (please read)

| Config | Takes effect |
|---------|--------------|
| `group_config` / `persona` | **immediately** (looked up on every message, no cache) — the next message follows the new value |
| Same-platform active agent params / models / tools / switch | **pre-validated & atomically hot-reloaded** (`reloaded: true`, zero-downtime, rolls back on build failure) |
| Cross-platform switch / platform credentials / vector recall settings | **persisted; requires graceful restart** (a top banner prompts and triggers one-click graceful restart with auto-reconnect) |
| `group_profile` | write **+ cache invalidation** (done automatically) |
| global `config.yaml` | first-boot seed + static service settings (`admin` / `log` / `update` / `control` defaults); manual edits require a restart |

**`group_config` auto-create**: the first time a group touches the bot, a snapshot row of the then-effective global values is auto-created. Consequences:

- the group is then **decoupled from globals** — changing `control.mode` / `control.state` in `config.yaml` no longer affects it; edit the group's row instead;
- `configured:false` is reachable only before the group ever touches the bot;
- DELETE is **not persistent** — the next message auto-recreates the row from the then-global values; there is currently no "permanently follow globals" operation (delete again manually if needed).

## 6. Security

- **Loopback binding** by default; remote management requires configuring a listen address plus an internal network / reverse proxy with TLS;
- **Accounts**: passwords stored as bcrypt hashes only; unified login-failure message; per-IP rate limiting on login/register; changing the password requires the old one;
- **Secrets**: an empty `jwt_secret` is auto-generated and persisted to `data/admin_jwt_secret` (0600); tokens/passwords/hashes never go into logs;
- **First-registration gate**: registration closes forever after the first account (fail-closed);
- **Fail-fast validation**: invalid input is always 4xx, never persisted as dirty data (deliberately distinct from the runtime "invalid falls back to default" tolerance);
- **Audit**: writes log a unified `admin config changed` audit (operator/resource/target/IP); no "action" endpoints (sending messages, group management) are exposed — those go through the bot-side Sender / GroupManager channels.

## 7. References

- Interface design & contract details (auto-create, cache invalidation, validation matrix): [admin-web-api-plan.md](../admin-web-api-plan.md)
- Logging conventions & trace_id: architecture [§17](../architecture.md)