# Contful CLI & MCP Server (v1.9.0)

> 🏠 [Back to root](../README.md) &nbsp;|&nbsp; 🇨🇳 [简体中文](cli-mcp.zh-CN.md) &nbsp;|&nbsp; 🇺🇸 English

v1.9.0 ships two tooling capabilities:

- **`contful` CLI** — schema export/import, entry read/write, media upload, and a `pull`/`push` Git workflow;
- **`contful mcp serve`** — an MCP (Model Context Protocol) server that exposes the same content capabilities to hosts such as Claude Code and Cursor.

Both share one HTTP client (`pkg/api`) and one auth model: **API Token** (`ctf_` prefix), scoped by the token's **scopes**.

---

## 1. Build

```bash
# repository root
./shell/build.sh                # artifacts: build/contful / build/contful-mcp

# or just the CLI
cd cli && go build -o ../build/contful .
```

---

## 2. Quick start

### Step 1 — create an API token

Console → **API Tokens**, pick scopes:

| Preset | scopes | Use case |
|--------|--------|----------|
| Read-only | `read` | query content only |
| Automation | `read` + `write_draft` | create drafts, edit content, upload media |
| Content editor | `read` + `write_draft` + `publish` | plus publish / unpublish |

> Any write scope implies `read` (normalized server-side to the fixed order
> `read,write_draft,publish,delete,schema_write`). Tokens created before v1.9.0 default to `["read"]`,
> so **upgrading never widens their permissions** — edit them in Console if they need write access.

### Step 2 — configure

```bash
contful init                     # interactive: base_url / token / site_id
export CONTFUL_BASE_URL=https://cms.example.com
export CONTFUL_TOKEN=ctf_xxxxxxxxxxxxxxxx
export CONTFUL_SITE_ID=0f0e...   # optional for tokens: the server backfills the bound site
contful status                   # base_url / site_id / scopes / schema count
```

Resolution order: `--base-url > CONTFUL_BASE_URL > config file`; `--token > CONTFUL_TOKEN > config file token > config file access_token (JWT)`.

Exit codes: `0` ok / `1` business error (4xx) / `2` usage or config error / `3` network or 5xx.

### Step 3 — try it

```bash
contful schema list
contful schema export -o ./schema            # idempotent (clean git diff)
contful entry create --schema article -f ./draft.yaml   # always creates a draft
contful entry publish <id>                   # needs the publish scope
contful pull article -o ./content
contful push ./content/entry/article/<id>.md # no-op when nothing changed
```

---

## 3. MCP server

### 3.1 Host configuration

```json
{
  "mcpServers": {
    "contful": {
      "command": "contful",
      "args": ["mcp", "serve"],
      "env": {
        "CONTFUL_BASE_URL": "https://cms.example.com",
        "CONTFUL_TOKEN": "ctf_xxxxxxxxxxxxxxxx",
        "CONTFUL_SITE_ID": "0f0e...",
        "CONTFUL_MCP_ENABLE_PUBLISH": "0"
      }
    }
  }
}
```

| Env | Required | Meaning |
|-----|----------|---------|
| `CONTFUL_BASE_URL` | ✅ | site root; derives `/admin/api/v1` and `/api/v1` |
| `CONTFUL_TOKEN` | ✅ | **API token only** (`ctf_`). JWT sessions cannot be used by MCP |
| `CONTFUL_SITE_ID` | ❌ | omit to use the token's bound site. MCP **always** serves the token's site; a conflicting value fails at startup |
| `CONTFUL_MCP_ENABLE_PUBLISH` | ❌ | default `0`; **only `"1"`** enables the publish group |

`X-Site-ID` is attached by the server and is **not** a tool argument. `stdout` is the protocol channel — all logs go to `stderr`.
v1.9 supports **stdio** only (no SSE/HTTP, no Resources/Prompts).

### 3.2 Startup self-check and tool clipping

`contful mcp serve` first calls `GET /admin/api/v1/tokens/self`:

| Result | Behaviour |
|--------|-----------|
| 401 | exit; stderr: `startup self-check failed: token invalid/expired/revoked (HTTP 401 ...)` |
| 403 | exit; stderr: `token lacks scope: read (HTTP 403 ...)` |
| 400 | exit; stderr: `CONTFUL_TOKEN must be a token starting with "ctf_"` (a JWT was used) |
| 200 | read `scopes`, intersect, and expose only the visible tools via `tools/list` |

**Visible tools = static registry (15) ∩ server scopes ∩ `CONTFUL_MCP_ENABLE_PUBLISH`**

| Group | Needs | Tools | Count |
|-------|-------|-------|-------|
| A · Read | `read` | `list_schemas` `get_schema` `list_entries` `get_entry` `list_assets` `get_entry_versions`\* `get_asset`\* | 7 |
| B · Write(draft) | `write_draft` | `create_entry` `update_entry` `upload_asset` `update_asset`\* `list_asset_folders`\* | 5 |
| C · Publish | `publish` **and** switch `=1` | `publish_entry` `unpublish_entry`\* `batch_publish`\* | 3 |

\* P1 tools. Default startup (`read`+`write_draft`, publish switch off) exposes **12** tools — the 8
"must-have" tools of PRD §7.2 plus 4 P1 read/write tools.

Clipped tools stay registered (they are just absent from `tools/list`), so calling one yields an
actionable message instead of `tool not found`:

- missing scope → `Permission denied: this token lacks the 'publish' scope. Ask the user to re-issue the token with publish scope, or draft-only.`
- switch off → `publish tools are not enabled in this MCP server (set CONTFUL_MCP_ENABLE_PUBLISH=1 ...)`

### 3.3 Publish has exactly two gates

1. the token carries the `publish` scope;
2. `CONTFUL_MCP_ENABLE_PUBLISH=1`.

There is **no** `confirm: true` style tool argument — for an LLM that is a fake gate.

### 3.4 Tool semantics

| Topic | Semantics |
|-------|-----------|
| `update_entry` | **merges by field name** (read-modify-write); pass `null` to clear a field. The underlying `PUT` is a full replace — the tool does the merge for you. It has **no `status` argument** |
| `create_entry` | **always creates a draft**; publish with `publish_entry` |
| media values | `{"asset_ids":["<asset-uuid>"]}` (an array even for single select); malformed → 400 `field <name>: <reason>` passed through verbatim |
| `populate` | at most **5** field names, **1 hop**; rejected client-side first |
| `_resolved` | a key may be **absent entirely** (asset deleted / other site) — not `null`, not `[]` |
| paging | list tools never auto-paginate |
| `schema` arg | UUID **or** slug, resolved through a 60s-TTL cache; miss → `unknown schema: <v>` |
| `upload_asset` | absolute path on the machine running the server; no delete capability in this tool set |
| `publish_entry` | side effects: emits `content.published` webhook and invalidates the openapi cache |
| errors | 401 auth / 403 names the missing scope / 404 not found or other site / 409 with `blocked[]` / 429 back off / 400 verbatim server `msg` |

---

## 4. Scope reference

| scope | allows |
|-------|--------|
| `read` | content / schema / asset reads, `/configs`, GraphQL |
| `write_draft` | create/update entries (no publish boundary crossing), upload/update assets |
| `publish` | publish / unpublish / batch publish, `PUT` across the published boundary |
| `delete` | delete entries / assets / folders (still guarded by 409 reference protection) |
| `schema_write` | modify content models |

Token requests cannot reach the token-management API at all (`/tokens*` is JWT-only); `GET /tokens/self` is the single exception.

---

## 5. Integration test suite

```bash
CONTFUL_BASE_URL=https://cms.example.com \
CONTFUL_JWT=<admin jwt> \
CONTFUL_SITE_ID=<site uuid> \
CONTFUL_CLI_BIN=./build/contful \
  ./shell/itest_v1.9.sh                 # all phases
  ./shell/itest_v1.9.sh --phase mcp     # MCP only: tool clipping, publish gates, update_entry merge
  ./shell/itest_v1.9.sh --list          # list phases
```

No credentials are embedded; created data is prefixed `itest-v190-` and cleaned up through the admin API (no SQL).

---

## 6. Known limitations

> **Fixed in v1.9.1** (these four old limitations no longer hold): `password` fields are redacted to `***` by default,
> clearing the *last* remaining field is expressible (`values: {}`), `version` increments on content edits, and the
> admin token channel is rate-limited per token (60 requests/minute by default). See the `[1.9.1]` section of `CHANGELOG.md`.

- `CONTFUL_SITE_ID` cannot switch sites — MCP always serves the token's bound site;
- the tool set is a **startup snapshot**: changing a token's scopes at runtime requires a restart;
- `password` field values are **redacted to `***`** by default (v1.9.1) in the results of `get_entry` / `list_entries` /
  `create_entry` / `update_entry` / `publish_entry` / `unpublish_entry` — any schema field with
  `field_type == "password"` is replaced, other fields are returned untouched. Disable with
  `CONTFUL_MCP_REDACT_PASSWORD=0` (**on by default**; only `"0"` turns it off — unset or any other value
  keeps it on, the opposite polarity of `CONTFUL_MCP_ENABLE_PUBLISH`).
  Redaction requires the content schema to be readable (`schema:read` → `read` scope): when the schema cannot be
  loaded the values are left **as-is** (rather than silently wiped to `***`, which would make the LLM believe the
  secret was cleared) and a WARNING is written to stderr; `create_entry` / `update_entry` additionally explain it in
  `_notes`. `get_entry_versions`' `values_snapshot` is **not** redacted — nothing in admin writes
  `contful_entry_versions` rows today, so that field is always empty (if `CreateVersion` is ever wired up, the
  redactor must be wired with it);
- clearing the *last* remaining field **is** expressible (v1.9.1): `PUT /content/entries/:id` with `"values": {}`
  clears **every** field value of that entry; omitting `values` or sending `null` still means "leave values alone".
  In MCP, pass `null` for a field in `update_entry` to clear it (it sends `values: {}` when the merge result is empty);
- `version` **does** increment on content edits (v1.9.1): when field values / `seo_title` / `seo_description` /
  `seo_keywords` / `sort_weight` / `locale` **actually change**, `version++`; status-only writes do not bump it, and
  entering `published` still bumps exactly once (a request that publishes *and* edits content is not bumped twice).
  `version_history` is **unchanged** — it stays a **publish log** (entries are appended only when entering
  `published`). Still do not use `version` as an optimistic lock — compare `updated_time` for concurrent edits
  (status-only writes leave `version` untouched);
- the admin token channel is **rate-limited per token** (v1.9.1, F38): **60 requests/minute/token** by default
  (Redis ZSET sliding window, key `ratelimit:admin:token:<tokenID>`); tune it with
  `CONTFUL_ADMIN_TOKEN_RATE_LIMIT` (positive integer; empty / non-numeric / `<= 0` falls back to 60). Over the limit
  returns `429 {"code":429,"msg":"token rate limit exceeded: this token is sending too many requests, retry later"}`;
  **fail-open** when Redis is unavailable (request is allowed, only logged). The check runs **after** successful
  authentication and **before** `last_used` is written; the **JWT channel is unaffected**.
