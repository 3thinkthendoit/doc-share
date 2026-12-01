# <img src="web/static/logo-mark.svg" height="36" alt="DocShare logo"/> DocShare

[中文说明](README.zh-CN.md) | English

A lightweight self-hosted documentation sharing platform built with Go and Gin. Write documents in Markdown, organize them with projects and categories, and share them via tokenized links — with password protection, access requests, comments & revisions, plus Open API / MCP integration.

## Features

### Documents

- **Markdown editor** — toolbar (bold/lists/code/link/image/table, etc.), live preview, XSS-sanitized rendering
- **Image upload** — paste or drag-and-drop; storage is either local disk (`/uploads`) or RustFS (S3-compatible)
- **Import** — convert `PDF` / `doc` / `docx` to Markdown in memory (no temp files on disk)
- **Export** — Markdown to `PDF` / `DOCX` (pure Go; no Chromium / Pandoc). HTML site → PDF needs headless Chromium (bundled in the official Docker image). Markdown PDF needs a CJK font (image ships Noto Sans SC)
- **List & filters** — search by title; filter by project, category, share status, ownership (mine / project-shared); pagination
- **Preview** — admin reader preview without incrementing view counts
- **Edit presence** — heartbeat warns when someone else is editing the same document
- **Visual canvas documents** — mind maps (simple-mind-map) / whiteboards (Excalidraw) / drawio diagrams as dedicated structured document types with live editor pages; the drawio editor is deployed standalone and connected via a single admin setting

### Sharing & access

- **Share links** — public `/s/:token`; revoke anytime
- **Password** — optional; generate / reset; copy title + link + password together
- **Expiry** — permanent / 1 / 7 / 30 days
- **Request access** — on password-protected shares, guests or signed-in users can apply with a display name; owners approve from share settings or the dashboard; approved viewers skip the password (site-wide toggle in admin settings)
- **Allow edit** — optionally let signed-in users edit the document on the share page; canvas documents (mind map / whiteboard / drawio) are supported too
- **View counts** — tracked on the reader page

### Collaboration

- **Comments** — on share pages for signed-in users and guests (rate-limited); owners/consoles can delete
- **Revisions** — automatic snapshots before share-page overwrites; list and roll back from the editor
- **Concurrency protection (optimistic locking)** — every content write carries a version; on conflict users are explicitly asked to overwrite or reload — silent overwrites are impossible
- **Approved request = unlocked** — same as entering the correct password: read and comment; save content if “allow edit” is on

### Projects & categories

- **Projects** — personal CRUD; attach documents; filter by name / owner (admins)
- **Members** — invite users with **view** / **edit** roles; members see project docs; can leave; only the owner manages members
- **Categories** — personal CRUD and sort order; deleting a category leaves documents uncategorized

### Document templates

- **Template management** — `/console/templates` maintains reusable document starters; the same editing experience as documents (Markdown editor / mind map / whiteboard / drawio), without sharing
- **Bindings** — optionally bind to a project and a category; once bound to a project, all members (view/edit roles) can use the template when creating documents; the bound category is applied by default
- **Create from template** — pick a template on the new-document page (canvas templates open in their own editor) or one-click "Use" from the template list; HTML site documents don't support templates

### Accounts & permissions

- **Register / login** — captcha; registration mode is admin-configurable: username / email (SMTP verification code) / phone (format check only); optional GitHub / Google login (credentials in config, toggles in System Settings; provider-verified emails can merge into an existing local account)
- **Profile** — nickname, email, phone, avatar; change own password
- **Roles** — `admin` (site-wide) / `viewer` (own workspace); enable/disable users
- **User admin** — create, edit, delete, reset password, change role and status

### Dashboard & console

- **Dashboard** — counts for documents, shares, users (admin), linked projects; recent documents
- **Pending access requests** — badge + modal list to approve/reject
- **System settings** (admin) — site name, logo, public domain, drawio editor URL; allow access requests; registration method; social-login toggles; SMTP (with test mail); storage local / RustFS (with connectivity test)
- **i18n** — English, 简体中文, 繁體中文

### Integrations

- **API keys** — create personal keys; enable/disable, reset secret (shown once), delete
- **Open API** — `/openapi/v1` with HMAC auth (AppKey + timestamp + nonce + signature); full CRUD for docs/projects/categories/templates as the key owner
- **In-app API docs** — `/console/apidoc` for signing rules and endpoints
- **MCP server** — zero-dependency Node stdio server for CodeBuddy / Claude / Cursor and similar clients to manage documents (including mind map / whiteboard / drawio canvases), projects, categories and templates

## Tech Stack

- Go 1.26, [Gin](https://github.com/gin-gonic/gin)
- MySQL via [GORM](https://gorm.io)
- Server-rendered HTML templates + vanilla JS/CSS (no frontend build step)
- Templates, static assets, and locale files embedded with `go:embed` (single binary)
- Session HMAC signing, bcrypt passwords, signed share credentials

## Quick Start

### 1. Requirements

- Go 1.26+
- MySQL 8.x (create an empty database first):

```sql
CREATE DATABASE doc_share DEFAULT CHARSET utf8mb4;
```

### 2. Configure

All settings live in `config.yaml` and can be overridden via environment variables. Placeholders support `${VAR}` and `${VAR:-default}` syntax.

| Variable | Required | Description |
|---|---|---|
| `DOC_SHARE_SESSION_SECRET` | Yes | HMAC key for sessions & share tokens (≥ 32 random chars). Server refuses to start without it. |
| `DOC_SHARE_DB_DRIVER` | No | `mysql` (default) or `postgres`; empty = auto-detect from DSN. See *PostgreSQL* below for the extra capabilities |
| `DOC_SHARE_DB_DSN` | No | MySQL DSN (default: `root:root@tcp(127.0.0.1:3306)/doc_share?charset=utf8mb4&parseTime=True&loc=Local`) or PostgreSQL connection string |
| `DOC_SHARE_PG_FTS` | No | PostgreSQL only: enable native full-text search with `zhparser` (default `true`) |
| `DOC_SHARE_RAG_SYNC_MINUTES` / `DOC_SHARE_RAG_WORKERS` | No | Vector index incremental sync interval (minutes, default `5`) and embedding worker count (default `4`) |
| `DOC_SHARE_EMBED_BASE_URL` / `DOC_SHARE_EMBED_MODEL` / `DOC_SHARE_EMBED_API_KEY` | No | Deployment-level fallback embedding endpoint (OpenAI-compatible `/embeddings`). Used when the *default* LLM config in the console has no embedding model. The Docker image pre-sets these to its built-in sidecar (`http://127.0.0.1:8000/v1`, `BAAI/bge-small-zh-v1.5`). Set `DOC_SHARE_EMBED_MODEL` to an empty string to disable the fallback |
| `DOC_SHARE_PORT` | No | Listen address (default `:8080`) |
| `DOC_SHARE_ADMIN_USER` | No | Initial admin username (default `admin`) |
| `DOC_SHARE_ADMIN_PASSWORD` | Required when seeding | Initial admin password; placeholder `admin123` is rejected on first seed unless `DOC_SHARE_ALLOW_INSECURE_DEFAULTS=true` |
| `DOC_SHARE_COOKIE_SECURE` | No | Set `true` behind HTTPS to mark session/share cookies Secure (default `false`) |
| `DOC_SHARE_GITHUB_*` / `DOC_SHARE_GOOGLE_*` | No | OAuth env fallback; prefer **System Settings → Social login** |
| `DOC_SHARE_UPLOAD_DIR` | No | Image upload directory (default `./uploads`) |
| `DOC_SHARE_UPLOAD_MAX_MB` | No | Max image size in MB (default `10`) |
| `DOC_SHARE_DEV` | No | `true` = serve templates/statics from disk for hot reload |
| `DOC_SHARE_DB_LOG` | No | `true` = enable GORM SQL logging |
| `DOC_SHARE_DRAWIO_URL` | No | Fallback drawio editor URL (recommended: configure it in admin **System Settings**, effective immediately) |
| `DOC_SHARE_ES_URL` | No | Elasticsearch base URL for full-text search (e.g. `http://127.0.0.1:8080`). **Empty = ES disabled**, search falls back to MySQL `LIKE`. |
| `DOC_SHARE_ES_INDEX` | No | ES index name (default `docshare_docs`) |
| `DOC_SHARE_ES_API_KEY` | No | ES API key (`Authorization: ApiKey <key>`); takes precedence over username/password |
| `DOC_SHARE_ES_USERNAME` | No | ES HTTP Basic username (used when `DOC_SHARE_ES_API_KEY` is empty) |
| `DOC_SHARE_ES_PASSWORD` | No | ES HTTP Basic password |
| `DOC_SHARE_ES_TIMEOUT_MS` | No | Per-query ES timeout in ms (default `2000`); on timeout/error search falls back to MySQL |
| `DOC_SHARE_ES_SYNC_MINUTES` | No | Background incremental index sync interval in minutes (default `5`) |
| `DOC_SHARE_FONT_DIR` | No | Directory with CJK fonts for PDF export (`NotoSansSC-Regular.ttf` / `NotoSansSC-Bold.ttf`). Official image defaults to `/usr/share/fonts/noto-sc`. Without fonts, Markdown PDF is unavailable; DOCX still works |
| `DOC_SHARE_CHROME_PATH` | No | Path to Chrome/Chromium for HTML→PDF. Official image defaults to `/usr/bin/doc-share-chrome`. Without a browser, HTML export fails (or set `DOC_SHARE_HTML_PDF_LEGACY=1` for a limited pure-Go fallback) |
| `DOC_SHARE_HTML_PDF_LEGACY` | No | `1`/`true`: fall back to pure-Go htmlpdf only when Chrome is missing (emergency; layout quality is poor) |

> **Official image size / memory**: the image bundles Chromium (hundreds of MB larger than a pure-Go image). HTML→PDF export peaks much higher than Markdown-only export — plan for **1GB+** container memory headroom (more under concurrent exports), plus pull bandwidth for the larger image.

> **Search backend**: with `DOC_SHARE_ES_URL` set, the app indexes all documents into ES (dual-write on edit + full rebuild on startup + periodic incremental sync) and serves search from ES; if ES is unset, unreachable, or errors, it transparently falls back to MySQL. MySQL always remains the access-control source of truth (ES results are re-filtered against MySQL on read). The bundled `Dockerfile.es` pre-installs the [analysis-ik](https://github.com/infinilabs/analysis-ik) Chinese analyzer, which is auto-detected (falls back to the standard analyzer if absent).

> For local debugging only, `DOC_SHARE_ALLOW_INSECURE_DEFAULTS=true` temporarily bypasses the mandatory session secret.

### PostgreSQL (optional): full-text search + knowledge-base RAG

DocShare runs on MySQL by default and can be switched to PostgreSQL (`database.driver: postgres`). On PG, two extra capabilities become available without Elasticsearch:

| Capability | Required extensions | What it does |
|---|---|---|
| **PG full-text search** (`search.pg_fts: true`) | `zhparser` | Chinese-aware full-text index on Markdown bodies (`tsvector` + GIN, maintained by a trigger). Query chain becomes **ES → PG full-text → `LIKE`**, falling back automatically if unavailable. |
| **Knowledge-base RAG** | `pgvector` | Markdown documents are chunked by heading, embedded, and stored in `doc_chunks` (HNSW cosine index). The AI tool `search_documents` then performs **hybrid retrieval** (vector + full-text, RRF-fused) and returns the most relevant snippet per document. The embedding endpoint is resolved in this order: (1) the *default* LLM config in **Console → LLM settings** with an **Embedding model** filled in — optionally pointing at a separate **Embedding endpoint** / key, otherwise sharing that config's base URL / API key; (2) the deployment-level fallback `DOC_SHARE_EMBED_BASE_URL` + `DOC_SHARE_EMBED_MODEL`. |

Both indexers run in the background: full rebuild on startup, write-time dual-write on edit, periodic incremental sync. Results are permission-scoped before being returned.

**Built-in embedding service (Docker).** The default `Dockerfile` is an **all-in-one** image: the app and a small OpenAI-compatible embedding sidecar (`deploy/embed/`, [fastembed](https://github.com/qdrant/fastembed) with `BAAI/bge-small-zh-v1.5`, ONNX on CPU, ~400 MB RAM, model pre-downloaded at build time) run in the same container. With PostgreSQL, semantic search therefore works out of the box — no external embedding API needed. Measured on a 6-core desktop CPU: ~9 ms per query embedding, ~50 ms per 16-chunk batch; documents become searchable within a few seconds of writing.

```bash
cp .env.pg.example .env.pg   # fill in POSTGRES_PASSWORD, DOC_SHARE_SESSION_SECRET, DOC_SHARE_ADMIN_PASSWORD
docker compose --env-file .env.pg -f docker-compose.pg.yml up -d --build
```

Variants:

- **Split sidecar** (isolate embedding CPU / swap the model): `docker compose --env-file .env.pg -f docker-compose.pg.yml --profile split up -d --build`, and set `DOC_SHARE_EMBED_INTERNAL=0` + `DOC_SHARE_EMBED_BASE_URL=http://embed:8000/v1` in `.env.pg`.
- **App-only image** (no Python/model, bring your own embedding endpoint): `docker build -f Dockerfile.slim -t doc-share:slim .`, then configure the embedding endpoint in the console or via `DOC_SHARE_EMBED_*`.
- **Without Docker**: `pip install -r deploy/embed/requirements.txt && python deploy/embed/server.py` (listens on `:8000`, honors `HF_ENDPOINT` for model download mirrors), then point `DOC_SHARE_EMBED_BASE_URL` at it. Contract tests: `pytest deploy/embed`.

**Migrating existing MySQL data**: the app can connect to both databases at once; run the one-shot migration tool (dry-run first):

```bash
MYSQL_DSN='root:pass@tcp(127.0.0.1:3306)/doc_share?parseTime=True&charset=utf8mb4' \
PG_DSN='postgres://docshare:pass@127.0.0.1:5432/doc_share?sslmode=disable' \
go run ./cmd/migrate-mysql-pg --dry-run   # row counts per table, nothing written
go run ./cmd/migrate-mysql-pg             # copy inside a single transaction + reset sequences
```

Soft-deleted rows are migrated too; IDs and timestamps are preserved. The MySQL DSN must include `parseTime=True`. Then set `DOC_SHARE_DB_DRIVER=postgres` (or `database.driver` in `config.yaml`) and start the app.

Related env vars: `DOC_SHARE_DB_DRIVER`, `DOC_SHARE_PG_FTS` (default `true`), `DOC_SHARE_RAG_SYNC_MINUTES` (default `5`), `DOC_SHARE_RAG_WORKERS` (default `4`), `DOC_SHARE_EMBED_BASE_URL` / `DOC_SHARE_EMBED_MODEL` / `DOC_SHARE_EMBED_API_KEY` (built-in sidecar by default in the Docker image), `DOC_SHARE_EMBED_INTERNAL` (all-in-one image only; `0` disables the in-container embedding process).

Site name, logo, registration mode, social-login toggles, SMTP, RustFS, and similar options are managed in **System Settings** (`/console/settings`) after login — no config file edits required.

> **Social login**: create a GitHub / Google OAuth app with Authorization callback URL `{site-domain}/auth/github/callback` or `/auth/google/callback`. Enter Client ID/Secret under **System Settings → Social login**, enable, and save (no restart). Env/config.yaml still work as fallback (non-empty System Settings values win). Provider-**verified** emails merge only into a local account whose email is also **verified**.

### 3. Run

```bash
export DOC_SHARE_SESSION_SECRET="change-me-to-a-random-string-32chars"
go run .
# or
go build -o doc-share .
./doc-share -config config.yaml
```

Visit `http://localhost:8080` and log in with the default admin account (change the password immediately).

## drawio Editor (optional, standalone)

drawio diagram documents require a standalone drawio editor ([jgraph/drawio](https://github.com/jgraph/drawio), Apache 2.0):

```bash
docker run -d --name drawio -p 8181:8080 --restart unless-stopped jgraph/drawio:24.7.5
```

Then fill **System Settings → drawio editor URL** with `http://<host>:8181` — effective immediately, no restart. Without it only drawio documents are unavailable; mind maps and whiteboards are unaffected.

- The URL must be reachable from **visitors' browsers** (the editor is loaded via iframe; for intranet deployments, use the intranet address)
- Priority: admin System Settings > `drawio.editor_url` in `config.yaml`
- In China, use `.github/workflows/mirror-drawio.yml` to sync the official image to Alibaba Cloud ACR first (manual trigger with version input, or weekly auto-sync with 4 secrets configured)

## Project Layout

```
main.go                 entry point, embedded assets (go:embed)
config.yaml             configuration with env placeholder support
internal/
  config/               YAML loading + ${VAR} expansion
  database/             GORM/MySQL init and auto-migration
  handler/              HTTP handlers (admin, open API, share, auth, upload)
  middleware/           auth / API-key / i18n middleware
  model/                GORM models
  router/               route registration
  session/              HMAC session signer
  storage/              local / RustFS storage
  i18n/                 locale bundle loader
  convert/              PDF / doc / docx → Markdown converters
  export/               Markdown → PDF / DOCX (pure Go); HTML → PDF (Chromium / legacy htmlpdf)
  util/                 helpers
web/
  templates/            HTML templates
  static/               CSS / JS
  locales/              en-US, zh-CN, zh-TW
mcp/
  mcp-server.js         zero-dependency MCP server (Node, stdio) wrapping the Open API
.github/
  workflows/            GitHub Actions (doc-share publish / drawio image mirror to Alibaba Cloud ACR)
```

## Development Mode

Set `DOC_SHARE_DEV=true` to read templates and static files directly from the `web/` directory — front-end changes take effect on browser refresh without recompiling or restarting. Keep it `false` in production (embedded assets).

## Main Pages & APIs

| Area | Paths |
|---|---|
| Landing | `GET /` |
| Auth | `GET/POST /login`, `GET/POST /register`, `POST /register/email-code`, `GET /captcha`, `GET/POST /logout`; OAuth `GET /auth/:provider`, `GET /auth/:provider/callback` (`github` / `google`) |
| Admin pages | `/console`, `/console/docs`, `/console/templates`, `/console/projects`, `/console/categories`, `/console/apikeys`, `/console/apidoc`, `/console/users`, `/console/settings` |
| Document APIs | `POST/PUT/DELETE /console/api/docs`, share `POST/DELETE /console/api/docs/:id/share` |
| Access requests | `POST /s/:token/access-request`; list/review `/console/api/access-requests`, `/console/api/docs/:id/access-requests` |
| Share | `GET/POST /s/:token`; comments `GET/POST /s/:token/comments`; save `PUT /s/:token/content` |
| Open API | `/openapi/v1/docs`, `/projects`, `/categories`, `/templates` (full CRUD, HMAC) |
| Upload / Convert | `POST /console/api/upload`, `POST /console/api/convert` |

> **Legacy compatibility**: `/admin/*` automatically redirects (307) to `/console/*` with method and query preserved — old bookmarks and external links keep working.

Full signing rules and error codes: in-app **API docs** at `/console/apidoc`.

## MCP Server (AI Client Integration)

`mcp/mcp-server.js` is a zero-dependency MCP server (Node >= 18, stdio transport) that wraps the Open API into 21 MCP tools, so AI clients such as CodeBuddy / Claude Desktop / Cursor can manage documents, projects, categories and templates directly.

### 1. Create an API Key

Create a key at `/console/apikeys` in the DocShare admin panel. You'll get an `AppKey` (prefix `ak_`) and a `Secret` (prefix `sk_`, shown only once). The key owner owns the resulting documents; permissions match the web UI.

### 2. Client Configuration

Add the server to your MCP client's `mcpServers` config:

```json
{
  "mcpServers": {
    "docshare": {
      "command": "node",
      "args": ["/path/to/doc-share/mcp/mcp-server.js"],
      "env": {
        "DOC_SHARE_BASE_URL": "http://127.0.0.1:9000",
        "DOC_SHARE_APP_KEY": "ak_xxx",
        "DOC_SHARE_SECRET": "sk_xxx"
      }
    }
  }
}
```

Alternatively, skip the env vars and create `mcp/mcp.config.json` (see `mcp/mcp.config.example.json`; git-ignored):

```json
{
  "baseUrl": "http://127.0.0.1:9000",
  "appKey": "ak_xxx",
  "secret": "sk_xxx"
}
```

Environment variables take precedence over the config file; `DOC_SHARE_BASE_URL` defaults to `http://127.0.0.1:9000`.

### 3. Available Tools

| Tool | Description |
|---|---|
| `docshare_list_docs` | Paged document list (without content), filterable by `project_id` / `category_id` |
| `docshare_get_doc` | Read a single document with full content (Markdown body / canvas JSON / drawio mxfile XML) |
| `docshare_create_doc` / `docshare_update_doc` / `docshare_delete_doc` | Document CRUD; `type` accepts `markdown` / `mindmap` / `board` / `drawio` (`content` is fully replaced on update; leave `title` empty to keep it) |
| `docshare_list_projects` / `docshare_create_project` / `docshare_update_project` / `docshare_delete_project` | Project management (documents become ungrouped after project deletion) |
| `docshare_list_categories` / `docshare_create_category` / `docshare_update_category` / `docshare_delete_category` | Category management (documents become uncategorized after category deletion) |
| `docshare_list_templates` / `docshare_get_template` / `docshare_create_template` / `docshare_update_template` / `docshare_delete_template` | Document template management (reusable starters; bind to projects & categories, shared with project members) |

## License

See [LICENSE](LICENSE).
