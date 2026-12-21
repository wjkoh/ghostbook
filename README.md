# GhostBook

A single-binary collaborative book studio where a team maintains one living Single Source of Truth, humans read cleanly on the web, and only AI agents write.

Read the design essay: [GhostBook: A Knowledge Base Only AI Agents Can Write](https://wjkoh.com/posts/ghostbook-a-knowledge-base-only-ai-agents-can-write/).

Every team member connects GhostBook to the AI app they already use: the Claude app, ChatGPT app, Gemini, Antigravity, Cursor, or CLI coding agents. Their AI agents read and edit the same project book simultaneously over remote MCP and ConnectRPC, committing every change to Git under that teammate's name and email with optimistic revision locks. Because the book always holds the latest numbers, decisions, and architecture in one canonical corpus, any teammate can ask their agent to derive a one-pager, a full report, an executive memo, or a slide deck directly from the book in seconds.

Under the hood, GhostBook ships as a single static Go binary with embedded Git, pure-Go SQLite FTS5 search and knowledge graph indexing, immutable revision permalinks, raw Markdown HTTP twins, an RSS 2.0 timeline feed, and 16 authoring tools. There is no web editor, no Node.js runtime, and no external CDN dependency.

## Companion Project: GhostTeam

GhostBook is the Context Layer of a two-repository open-source stack paired with [GhostTeam](https://github.com/wjkoh/ghostteam).

| Layer | Repository | Responsibility |
| :--- | :--- | :--- |
| **Context Layer** | [wjkoh/ghostbook](https://github.com/wjkoh/ghostbook) | Git-canonical Master Book, versioned Markdown chapters, entity Knowledge Graph in `ONTOLOGY.json`, and Streamable HTTP MCP server. |
| **Execution Layer** | [wjkoh/ghostteam](https://github.com/wjkoh/ghostteam) | Single-binary Go AI agent team routing Telegram, email, meetings, calendar events, and GitHub pull requests through fail-closed policy gates, blind multi-persona reviews, and a web Approval Inbox. |

GhostBook runs standalone with any MCP client, including Claude, ChatGPT, Gemini, Antigravity, and Cursor. Pairing GhostBook with [GhostTeam](https://github.com/wjkoh/ghostteam) adds an always-on team agent daemon that compiles meeting notes and group discussions into attributed GhostBook commits through blind editorial auditors and cites exact chapter links in teammate replies. Read the [GhostTeam release post](https://wjkoh.com/posts/ghostteam/).

## Before and After GhostBook

| Workflow | Before GhostBook | After GhostBook |
| :--- | :--- | :--- |
| **Multi-person AI collaboration** | Each teammate chats in an isolated Claude, ChatGPT, or Gemini thread and manually copy-pastes snippets into shared docs. | Every teammate connects their preferred AI app to the same GhostBook URL. All agents read and patch the same living chapters simultaneously. |
| **Deriving one-pagers, reports, and decks** | Someone spends hours reconciling five stale docs and Slack threads before drafting a memo or slide deck, and numbers drift immediately. | Any teammate asks their agent to read the live book and generate a one-pager, board report, or slide deck grounded in the latest revision. |
| **Concurrent edits without overwrites** | Parallel edits clobber each other or create conflicting copies like Strategy_v7_FINAL_bob.docx. | Optimistic Git revision locks require exact patches against the latest SHA, so concurrent agents merge cleanly and never silently overwrite work. |
| **Provenance and audit trail** | Nobody remembers who changed a pricing assumption, when a metric moved, or why a section disappeared. | Every agent edit writes a real Git commit attributed to the human co-author, with section-level Git blame, unified diffs, and immutable /rev/rN permalinks. |
| **Reading vs. editing ergonomics** | Wiki tools and cloud docs mix clumsy WYSIWYG editors with cluttered toolbars, breaking math, diagrams, and print layouts. | Humans get a distraction-free serif book with KaTeX math, Mermaid diagrams, sanitized SVG vector figures, dark mode, RSS timeline updates, and US-Letter print output. |
| **Cross-tool AI ingestion** | Sharing context with another AI tool means exporting PDFs or pasting massive text blobs that go stale immediately. | Every chapter, diagram, and historical revision has a live .md twin, plus /llms.txt and /llms-full.txt for instant ingestion by any AI fetcher. |

## Real-World Use Cases

- **Product and strategy launch books:** A founder using Claude, a product lead using ChatGPT, and an engineer using Antigravity or Cursor co-author one living strategy book covering market research, pricing, roadmap, and risks. Before a leadership review, any of them tells their agent to pull Chapters 1 through 4 and draft a 2-page executive brief or a 12-slide board deck that matches the book's exact numbers.
- **Engineering architecture handbooks:** Backend, infrastructure, and security engineers connect their coding agents to one GhostBook. When an engineer ships a schema or protocol change, their agent patches the relevant chapter, updates the Mermaid diagram, and leaves a TODO callout for another teammate to verify a benchmark.
- **Investment memos and research bibles:** Analysts and partners continuously update diligence findings, competitor profiles, and meeting briefings through their AI assistants. On committee day, they export a print-ready US-Letter packet or generate a tailored LP one-pager directly from the latest revision.
- **Cross-functional deal and onboarding playbooks:** Sales, legal, and operations teams keep one canonical playbook updated after every customer call, letting any teammate's AI agent answer questions via SQLite FTS5 search or draft customer-specific proposals without hunting through folders.

## How GhostBook Compares to Open-Source Alternatives

GhostBook is intentionally narrow: a single self-hosted Go binary with no browser editor, where every write comes from an AI agent over MCP or ConnectRPC into Git. Compare it side by side with other self-hosted, OSI open-source knowledge bases:

| Project | License & Stack | Storage & Provenance | Authoring & MCP | Best Choice When |
| :--- | :--- | :--- | :--- | :--- |
| **GhostBook** | Apache 2.0 · Single static Go binary, SQLite FTS5 | Embedded Git with per-author commits, section blame, optimistic SHA locks, and /rev/rN permalinks | Agent-only writes via built-in MCP, ConnectRPC, and OpenAPI; live STYLE_GUIDE.md instructions; /llms.txt and .md twins | Teams collaborating across Claude, ChatGPT, Gemini, or coding agents who want one Git-audited, read-only web book in 30 to 60 MB RAM |
| **BookStack** | MIT · PHP (Laravel) + MySQL or MariaDB | SQL database organized into shelves, books, chapters, and pages; page revisions without native Git | Browser WYSIWYG and Markdown editor; no built-in MCP server (community bridges over REST API) | Non-technical teams needing direct browser editing with structured shelves, books, and role permissions |
| **Wiki.js** | AGPL-3.0 · Node.js / TypeScript + PostgreSQL | Relational database with optional Git repository synchronization | Browser-first modular wiki with optional built-in MCP server (/_mcp) | Teams wanting a customizable browser wiki with granular permissions and many authentication providers |
| **Docmost** | AGPL-3.0 core · Node.js / TypeScript + PostgreSQL + Redis | Relational database and Redis with page history and Mermaid/Excalidraw/Draw.io diagrams | Real-time multiplayer browser editor; built-in MCP and enterprise governance live in paid Enterprise Edition | Teams wanting Notion-like live multiplayer typing directly in the browser |
| **OtterWiki** | MIT · Python (Flask) + Git | Plain Markdown files stored directly in Git with commit history and diffs | Browser Markdown editor; no built-in MCP server or raw AI HTTP endpoints | Teams wanting a minimalist Git-backed wiki edited directly by humans in a browser |
| **SilverBullet** | MIT · Rust server + TypeScript (CodeMirror 6) client | Plain Markdown folder on disk without native per-author Git commits or section blame | Malleable live browser editor with Space Lua, multi-user support, and a built-in server-mcp crate | Power users or teams wanting a programmable live Markdown workspace with custom Lua scripting |
| **mdBook / MkDocs / Hugo** | MPL-2.0 / BSD-2-Clause / Apache 2.0 · Static site generator | Plain Markdown in Git with full Git commits, diffs, and blame | Local Git checkouts and pull requests; no live server or remote MCP endpoint | All-engineering teams comfortable with Git PRs who want static HTML and zero running server |

### Choosing Quickly

- **Choose GhostBook** when teammates work in different AI apps (Claude, ChatGPT, Gemini, Antigravity, Cursor) and you want zero-maintenance single-binary hosting, real per-author Git commits, live style-guide enforcement, and clean reading without browser editing.
- **Choose BookStack, Wiki.js, Docmost, or OtterWiki** when humans need to type, format, or co-edit directly inside a browser UI.
- **Choose SilverBullet** for a programmable live Markdown workspace with Space Lua, or **mdBook / MkDocs / Hugo** when an all-engineering team already manages documentation through Git pull requests.

## Preview

The screenshots below were captured from a live 10-commit GhostBook session authored entirely through Streamable HTTP MCP calls across three co-authors.

### Editorial Timeline & Open Callouts (Light Mode)

![GhostBook editorial timeline with synthesized milestones, revision badges, and open editorial callouts](docs/screenshots/01-timeline.png)

### Chapter Reader with Mermaid Diagrams & KaTeX Math (Light Mode)

![GhostBook chapter view rendering a Mermaid architecture diagram, KaTeX display math, and a comparative table](docs/screenshots/02-chapter.png)

### Agent-Authored Vector Figures (Sanitized SVG, Light Mode)

![GhostBook chapter view rendering a Caddy code block, sizing table, and an agent-authored sanitized SVG traffic boundary and memory schematic](docs/screenshots/05-svg-figures.png)

### Full-Width Executive Slide Decks (Fenced SVG Slides, Light Mode)

Author 16:9 presentation slides directly inside chapters with fenced `svg slide` blocks. Use **Save Slides PDF** in the chapter topbar to export only the 16:9 widescreen slides with zero speaker notes, comments, or browser margins, or use **Save PDF** / `Cmd+P` (`Ctrl+P` on Windows/Linux) to print a mixed PDF with all slides first (US Letter Landscape) followed by speaker notes, prose, and comments in US Letter Portrait with 1-line slide cross-references.

![GhostBook chapter view rendering a full-width 16:9 executive briefing SVG slide with Save Slides PDF in the topbar plus Present and Open SVG footer controls](docs/screenshots/06-svg-slides.png)

### Full-Viewport Slide Present Mode (Screen-Share Ready)

Click any `svg slide` or press **Present** to open a distraction-free matte dark presentation stage with a minimal pill HUD (`← · 1 / 2 · → · ×`) that auto-fades after 1 second of desktop inactivity (2.5 seconds on touchscreens with 44 px thumb targets and iOS safe-area insets) and supports `←` / `→` arrow keys on desktop plus left/right swipe on mobile (`Esc` to close). Pair it with your browser's native full-screen button to present live over Zoom or in a conference room directly from the canonical book without exporting slides.

![GhostBook full-viewport slide Present mode rendering a 16:9 Atlas Systems executive slide on a matte dark stage with a minimal auto-fading navigation pill](docs/screenshots/07-present-mode.png)

### Site-Wide Dismissible Announcement Bar (book.json, Light Mode)

Configure an optional `announcement` block in `src/book.json` (`BOOK_CONFIG`) to display a thin, muted full-width strip above the navigation bar across `/` and every chapter page. Readers can dismiss it per browser (persisted by `id` in `localStorage` with zero pre-paint flash under strict CSP), and it is automatically hidden in Present mode, print views (`/print` and `Cmd+P`), and raw Markdown exports.

![GhostBook chapter view with a full-width dismissible top announcement bar above the sidebar and Contents menu bar](docs/screenshots/08-announcement-bar.png)

### Read-Only Action Board (`/board`, Light Mode)

Open `TODO`, `Comment`, and `Question` editorial callouts across every chapter surface in a filterable Kanban and table system view (`/board` and `/board.md`) alongside `Recently Resolved (14d)` items derived from Git commit diffs. Filter by owner, chapter, text, or `14d+` overdue status with shareable URLs and hand any card straight to an AI agent via **Copy AI Prompt**.

![GhostBook Action Board aggregating open TODOs, review comments, open questions, overdue flags, and owner filters](docs/screenshots/09-action-board.png)

### Interactive Ontology Knowledge Graph (`/graph`, Light Mode)

Define typed domain entities and directed semantic relations in `src/ONTOLOGY.json` (via the `update_ontology` MCP tool) and explore them in the self-hosted `Cytoscape.js` `/graph` viewer alongside automatic `/chapters` cross-links and entity alias mentions. The Ontology-first canvas renders distinct shapes by entity type, directed curved relation labels, hover 1-hop preview, click focus mode (`1-hop` / `2-hop` / `All`), `Show Chapters` and `Hide Orphans` toggles, a full-viewport **Expand** toggle, layout switching (`Force`, wrapped top-down `Hierarchical` tree, `Concentric`), and a clickable provenance inspector linking directly to source chapters.

![GhostBook interactive Cytoscape.js ontology knowledge graph showing Atlas Systems Handbook entities, typed directed relations, layout controls, and provenance filters](docs/screenshots/12-ontology-graph.png)

### Operator Custom CSS (`--custom-css-file`) & Korean UI Localization (`language: "ko"`)

Pass `--custom-css-file deploy/examples/workspace.css` to reskin GhostBook into a sans-serif Confluence-style workspace without forking templates, and set `"language": "ko"` in `src/book.json` to localize reader chrome, dates, **Save PDF** (`PDF로 저장`), and the Action Board (`작업 보드`) with zero restart.

![GhostBook Action Board with deploy/examples/workspace.css and Korean UI chrome localization](docs/screenshots/10-workspace-css-ko.png)

![GhostBook chapter view with deploy/examples/workspace.css, Korean topbar controls, and Save PDF button](docs/screenshots/11-chapter-workspace-css-ko.png)

### Section-Level Git Blame & Unified Diffs (Dark Mode)

![GhostBook chapter history showing multi-author Git blame attribution and commit unified diffs](docs/screenshots/03-history-blame.png)

### Co-Author Remote MCP Setup Guide (Dark Mode)

![GhostBook co-author setup guide with personalized remote MCP endpoint and Claude Code CLI snippet](docs/screenshots/04-mcp-guide.png)

## Quickstart

Build or install GhostBook with Go 1.26.2 or newer, or download a precompiled binary from [GitHub Releases](https://github.com/wjkoh/ghostbook/releases).

```bash
go install github.com/wjkoh/ghostbook/cmd/ghostbook@latest
```

Or install with Homebrew:

```bash
brew install wjkoh/tap/ghostbook
```

### Try Interactive Demo Mode (Zero Setup)

Launch a local prepopulated demo book (`Atlas Systems Handbook`) with 14 multi-author commits, a pre-seeded `src/ONTOLOGY.json` domain ontology powering the interactive `/graph` `Cytoscape.js` explorer, Mermaid diagrams, sanitized agent-authored SVG figures (a read-latency chart patched across revisions, a single-VM traffic boundary schematic, and a full-width two-slide 16:9 executive deck using `svg slide` with full-viewport dark-stage **Present** mode, 1-second auto-fading HUD, `←` / `→` deck stepping, one-click **Save Slides PDF** 16:9 slides-only export, and **Save PDF** / `Cmd+P` mixed landscape-slides + portrait-notes printing), KaTeX math, section-level Git blame, open editorial callouts, a renamed chapter, a retired draft permalink, and ready-to-use local MCP credentials.

Without cloning or installing anything (Go or Nix):

```bash
go run github.com/wjkoh/ghostbook/cmd/ghostbook@latest demo
```

```bash
nix run github:wjkoh/ghostbook -- demo
```

Or if GhostBook is already installed:

```bash
ghostbook demo
```

By default, `ghostbook demo` runs on `http://127.0.0.1:8090` in an ephemeral temporary directory cleaned up on exit. Pass `--data-dir ./demo-data` to keep local edits across restarts (or inspect them offline with `ghostbook lint --data-dir ./demo-data`), `--reset` to re-seed fresh demo data, or `--large` to seed a deterministic 135-entity synthetic large graph (200+ relations, 52 chapters) for large-graph QA.

### Start Your Own Book

Register your first co-author. GhostBook creates a local SQLite database and prints your personalized Setup Guide and remote MCP URLs:

```bash
ghostbook authors add \
  --data-dir ./data \
  --base-url http://127.0.0.1:8090 \
  --id wjkoh \
  --name "Woojong Koh" \
  --email wjkoh@example.com \
  --badge "Lead Author"
```

Start the server:

```bash
ghostbook \
  --addr 127.0.0.1:8090 \
  --data-dir ./data \
  --base-url http://127.0.0.1:8090 \
  --book-title "Engineering Handbook"
```

Open http://127.0.0.1:8090 in a browser to read the starter book, or open the printed Guide URL to copy ready-made MCP connection snippets for Claude, ChatGPT, Gemini, Antigravity, and Cursor.

## Architecture

| Subsystem | Implementation | Purpose |
| --- | --- | --- |
| Storage | Embedded go-git + pure-Go SQLite WAL & FTS5 | Every chapter edit is an atomic Git commit indexed in memory and SQLite with zero CGo dependencies. |
| Authoring Protocols | Streamable HTTP MCP + ConnectRPC + OpenAPI 3.1 | Exposes the same 16 tools across MCP, ConnectRPC JSON/Protobuf, and ChatGPT Custom GPT Actions. |
| Human Reader | Server-rendered HTML + vendored KaTeX, Mermaid, Cytoscape.js & SVG sanitizer | Instant page loads with zero external CDNs, strict Content Security Policy, interactive `/graph` ontology explorer, sandboxed fenced `svg` figures, full-width `svg slide` decks with screen-share Present mode (1s auto-fading HUD + arrow-key stepping), and US-Letter print stylesheets. |
| AI HTTP Discovery | /llms.txt, /llms-full.txt, /book.md, and .md twins | Any browser or AI link fetcher can retrieve exact raw Markdown via .md suffixes or Accept: text/markdown. |
| Revision Lineage | Immutable /rev/rN permalinks and /feed.xml RSS 2.0 | Historical chapters and Mermaid diagrams remain permanently citable even after chapters are renamed or retired. |
| Operational Safety | Loopback-only pprof + idle-window staged upgrades | Diagnostics stay off public interfaces, and production upgrades wait for a quiet window before restarting. |

## Authoring Tools

All 16 tools are served over both MCP at /u/{email}:{secret}/mcp and ConnectRPC at /u/{email}:{secret}/book.v1.BookService/{Method}.

| Tool | Role |
| --- | --- |
| get_table_of_contents | List parts, chapter slugs, revision SHAs, word counts, and open editorial callouts. |
| read_chapter | Fetch full or line-sliced raw Markdown with revision metadata for safe patching. |
| search_book | Run SQLite FTS5 BM25 search across the whole book or return 1-based line matches within one chapter. |
| list_recent_changes | Inspect chronological Git commits with sequential revision numbers and author attribution. |
| get_commit_diff | Retrieve unified diffs and per-chapter stats for any commit SHA or revision number. |
| get_chapter_blame | Inspect line-by-line Git blame attribution for a chapter. |
| list_agent_activity | Query the SQLite audit log of recent MCP and ConnectRPC tool calls. |
| patch_chapter | Apply exact single- or multi-hunk replacements under optimistic revision locks with lint checks. |
| create_chapter | Create a new Markdown chapter and register it in SUMMARY.md under a chosen Part or parent chapter. |
| rename_chapter | Move or retitle a chapter while recording a permanent redirect from the old slug. |
| delete_chapter | Retire a chapter from the active book while preserving historical revision permalinks and optional redirect banners. |
| revert_chapter_revision | Restore a chapter to any prior commit SHA or rN revision as a forward Git commit. |
| report_platform_feedback | Log structured bug reports or feature requests to SQLite and optionally alert maintainers via Resend. |
| query_graph | Query the derived SQLite knowledge graph by node ID or fuzzy entity alias, inspect backlinks, and traverse bounded 1-3 hop neighborhoods. |
| update_ontology | Apply optimistic-locked additions, updates, or removals to entity_types, relation_types, entities, and directed relations in src/ONTOLOGY.json. |
| audit_book_health | Run deterministic offline health checks across chapters, src/ONTOLOGY.json, and open callouts (also exposed via ConnectRPC `AuditBookHealth` and CLI `ghostbook lint`). |

### Offline Health Auditing (`ghostbook lint`)

Run deterministic structural and editorial drift checks offline against any initialized book directory (without invoking an LLM or starting the HTTP server):

```bash
ghostbook lint --data-dir ./data [--json] [--strict] [--max-findings 100]
```

Both `ghostbook lint` and the `audit_book_health` MCP / `AuditBookHealth` ConnectRPC tool report five deterministic checks:

1. **Broken chapter links:** internal `/chapters/<slug>` links whose target slug is missing from active chapters.
2. **Orphan ontology entities:** entities in `src/ONTOLOGY.json` with zero incident relations and zero prose mentions.
3. **Stale `primary_chapter_slug`:** ontology entities pointing to a non-existent or retired chapter slug.
4. **Noisy aliases:** entity aliases that are too short or match too broadly across chapters.
5. **Overdue callouts (`>14d`):** open `TODO`, `Comment`, or `Question` callouts dated more than 14 days ago.

Pass `--strict` in CI or pre-publish hooks to exit non-zero whenever any finding is reported.

## HTTP Endpoints

| Route | Format | Description |
| --- | --- | --- |
| / and /timeline | HTML / Markdown | Editorial timeline front page with recent milestones and open callouts. |
| /graph, /graph.json, /graph.md | HTML / JSON / Markdown | Interactive self-hosted Cytoscape.js knowledge graph explorer plus JSON and Markdown graph exports. |
| /chapters/{slug} | HTML / Markdown | Live chapter view; append .md or send Accept: text/markdown for raw bytes. |
| /chapters/{slug}/rev/{rN} | HTML / Markdown | Immutable historical permalink pinned to a revision number or Git SHA. |
| /chapters/{slug}/rev/{sha}/diagrams/{n} | HTML / Mermaid | Standalone revision-pinned Mermaid diagram viewer; append .mmd for raw Mermaid source. |
| /chapters/{slug}/rev/{sha}/figures/{n}.svg | image/svg+xml | Standalone revision-pinned sanitized SVG figure served with sandboxed CSP (`default-src 'none'; sandbox`). |
| /llms.txt, /llms-full.txt, and /book.md | text/markdown | Machine-readable index and full-book Markdown compilation at HEAD or /rev/{rN}. |
| /feed.xml, /rss.xml, /timeline.xml | application/rss+xml | RSS 2.0 feed of synthesized editorial milestones with ETag and conditional GET support. |
| /search, /changelog, /activity, /print | HTML | Server-rendered full-text search, Git log, agent audit log, and US-Letter print view. |
| /guide, /api-docs, /openapi.json | HTML / JSON | Co-author setup guide, Scalar API Reference, and OpenAPI 3.1 specification. |
| /healthz | application/json | Live health probe reporting HEAD SHA, revision number, and chapter counts. |

## Configuration

Every option can be passed as a CLI flag or set through an environment variable.

| Flag | Environment Variable | Default | Purpose |
| --- | --- | --- | --- |
| --addr | GHOSTBOOK_ADDR | :8090 | Primary HTTP listen address. |
| --pprof-addr | GHOSTBOOK_PPROF_ADDR | disabled | Optional loopback-only pprof address such as 127.0.0.1:6060. |
| --data-dir | GHOSTBOOK_DATA_DIR | ./data | Directory storing repo/ and book_studio.db. |
| --base-url | GHOSTBOOK_BASE_URL | http://127.0.0.1:8090 | Canonical public URL for links, RSS, and OpenAPI. |
| --book-title | GHOSTBOOK_TITLE | GhostBook | Display title shown in headers, RSS, and /llms.txt. |
| --book-kicker | GHOSTBOOK_KICKER | Living Book | Subtitle displayed in the reader sidebar. |
| --mcp-name | GHOSTBOOK_MCP_NAME | ghostbook | MCP server identifier advertised in setup snippets. |
| --hide-powered-by | GHOSTBOOK_HIDE_POWERED_BY | false | Hide the Powered by GhostBook link in the reader sidebar footer. |
| --authors-file | GHOSTBOOK_AUTHORS_FILE | empty | JSON array of co-authors synced on startup without rotating existing secret keys. |
| --allowed-hosts | GHOSTBOOK_ALLOWED_HOSTS | empty | Comma-separated Host header allowlist for reverse-proxy deployments. |
| --url-prefix-strip | GHOSTBOOK_URL_PREFIX_STRIP | empty | Optional subpath prefix stripped before routing. |
| --extra-llms-file | GHOSTBOOK_EXTRA_LLMS_FILE | empty | Optional Markdown file appended to /llms.txt. |
| --custom-css-file | GHOSTBOOK_CUSTOM_CSS_FILE | empty | Optional operator-controlled additive CSS file (max 256 KiB) served after studio.css; see deploy/examples/workspace.css. |
| --banned-words | GHOSTBOOK_BANNED_WORDS | empty | Comma-separated custom terms flagged by the authoring linter. |
| --remote-url | GITHUB_REMOTE_URL | empty | Optional Git remote URL for periodic background sync; authenticate with GITHUB_SSH_KEY_PATH or GITHUB_PAT. |
| --sync-interval | GHOSTBOOK_SYNC_INTERVAL | 60s | Interval between background Git remote syncs. |
| --send-invites | GHOSTBOOK_SEND_INVITES | false | Send pending co-author invite emails on startup via Resend. |
| --resend-api-key | RESEND_API_KEY | empty | Optional Resend API key for invites and operational alerts. |
| --mail-from | GHOSTBOOK_MAIL_FROM | empty | Sender address for outgoing Resend emails. |
| --mail-reply-to | GHOSTBOOK_MAIL_REPLY_TO | empty | Reply-To address for outgoing Resend emails. |
| --alert-recipients | GHOSTBOOK_ALERT_RECIPIENTS | empty | Comma-separated maintainer email addresses for operational alerts. |
| --gemini-api-key | GEMINI_API_KEY | empty | Optional Gemini API key for synthesizing front-page timeline milestones. |
| --gemini-model | GEMINI_MODEL | gemini-2.5-flash | Optional Gemini model override for timeline synthesis. |
| --vertex-project | VERTEX_PROJECT | empty | Optional GCP project ID for Vertex AI timeline synthesis. |
| --vertex-location | VERTEX_LOCATION | global | Optional GCP region for Vertex AI timeline synthesis. |
| --vertex-credentials-file | VERTEX_CREDENTIALS_FILE | empty | Path to a GCP service account JSON key for Vertex AI. |
| --briefing-debounce | GHOSTBOOK_BRIEFING_DEBOUNCE | 10m | Quiet period before synthesizing new timeline milestones. |

To accept GitHub push webhooks at /webhooks/github, set GITHUB_WEBHOOK_SECRET in the server environment.

### Book-Level Customization (No Restart Needed)

Editorial rules and book-level settings live inside the Git repository alongside chapters so co-authors can inspect and update them via MCP (`read_chapter` / `patch_chapter`) with full commit history and immediate hot-reload:

- **Style Guide & Live MCP Instructions (`src/STYLE_GUIDE.md`):** Viewable at `/STYLE_GUIDE` (linked in the sidebar) and `/STYLE_GUIDE.md`. Every new MCP connection receives `src/STYLE_GUIDE.md` as its live server `Instructions`.
- **Optional Book Configuration (`src/book.json`):** Viewable at `/book.json` and editable via slug `BOOK_CONFIG` (strictly validated before committing). Supports `title`, `kicker`, `language` (sets `<html lang>` and built-in reader UI chrome localization for `en` and `ko`), `hide_powered_by`, `lint` (`max_heading_chars`, `forbid_em_dash`, `banned_words`), `timeline.prompt_guidance`, `announcement` (`id`, `text`, `link_label`, `link_url`, `dismissible`), and `extra_llms_markdown`. Omitted fields inherit server CLI/env defaults.
- **Domain Ontology & Knowledge Graph (`src/ONTOLOGY.json`):** Viewable at `/graph` (interactive self-hosted `Cytoscape.js` explorer), `/graph.json`, and `/graph.md`, and mutated via `update_ontology` with optimistic revision locks and canonical JSON sorting. Agents traverse typed entities, directed relations, chapter backlinks, and alias mentions via `query_graph`.
- **Read-Only Action Board (`/board` and `/board.md`):** Automatically indexes every open `TODO`, `Comment`, and `Question` editorial callout across chapters plus `Recently Resolved (14d)` items derived from Git commit diffs into a filterable Kanban and table system view (shareable filter URLs, `14d+` overdue flags, and one-click `Copy AI Prompt` buttons). Per-chapter **Save PDF** sits alongside **History & Blame** in every chapter topbar, and slide chapters add a primary **Save Slides PDF** button (`슬라이드 PDF 저장` in Korean) that exports edge-to-edge 16:9 widescreen slides with zero notes, comments, or browser margins.
- **Operator Additive Styling (`--custom-css-file`):** Load an optional server-side stylesheet after `studio.css` (capped at 256 KiB, cache-busted under strict `style-src 'self'` CSP, never MCP-writable). Because `studio.css` uses CSS `@layer`, unlayered `:root` token overrides cleanly reskin fonts, palette, and tables without forking templates (see `deploy/examples/workspace.css`).
- **Admin Security Boundary & Scoped Author Permissions:** Infrastructure settings (`--allowed-hosts`, `--base-url`, `--custom-css-file`, API keys, SSH `known_hosts`) and co-author provisioning (`ghostbook authors add|list|revoke|rotate-key`) remain strictly server-side outside the Git repository. Co-authors configured in `authors.json` support optional per-role permission boundaries via `scopes` (e.g. read-only, chapter-write, ontology-write) and `allowed_chapter_prefixes` to restrict which chapter slugs an agent may mutate.

Example `announcement` block in `src/book.json` (accepts `https://`, `http://`, or root-relative `/...` links; omit `id` to auto-derive a content hash that re-shows whenever the text or link changes):

```json
{
  "announcement": {
    "id": "v2-4-review",
    "text": "Atlas Systems v2.4 failover benchmark is live for engineering review.",
    "link_label": "Read Failover Runbook →",
    "link_url": "/chapters/01a-failover-runbook",
    "dismissible": true
  }
}
```

## Production Deployment

### Why a Single Small VM (Not Cloud Run or Cloudflare Workers)

GhostBook is a single-writer stateful server backed by a local Git repository and a SQLite WAL database on POSIX disk, plus background Git remote sync and editorial timeline goroutines.

- **Do not use Google Cloud Run or serverless containers for a writable book:** Local container disks are ephemeral, edits disappear on scale-to-zero or container recycles, and network filesystems such as GCS FUSE do not provide the POSIX file locking required by SQLite WAL.
- **Do not try to run GhostBook inside Cloudflare Workers:** Workers execute JavaScript and WebAssembly isolates rather than a persistent Linux binary with local Git and SQLite storage.
- **Use one small VM or always-on host with a persistent disk:** GhostBook typically uses 30 to 60 MB of RAM, so a single GCE Always Free e2-micro VM, a small VPS, or a home server runs GhostBook and a TLS reverse proxy comfortably for free or a few dollars per month. Pair it with a private GitHub repository via GITHUB_REMOTE_URL for automatic off-box Git backups.

### Recommended Setup: GCE Always Free e2-micro + Caddy + Cloudflare DNS

Remote MCP clients such as the Claude app, ChatGPT app, and Gemini require a valid public HTTPS certificate. GhostBook intentionally binds plain HTTP on loopback, so you place an HTTPS reverse proxy in front of it.

Caddy is not strictly required; Nginx, Traefik, HAProxy, or Cloudflare Tunnel work too. Caddy is the recommended default because it provisions and renews Let's Encrypt TLS certificates automatically with zero certbot maintenance and handles HTTP-to-HTTPS redirects and compression in a 25-line config file.

1. **Create a GCE e2-micro VM:** Provision one instance in an Always Free region such as us-west1, us-central1, or us-east1 with a 30 GB standard persistent disk, allowing inbound TCP ports 80 and 443 only. Never expose ports 8090 or 6060 on the firewall.
2. **Point your domain in Cloudflare DNS or another DNS provider:** Create an A record for your hostname, such as book.example.com, pointing to the VM's IP address. If you use Cloudflare, keep the record set to DNS only with the grey cloud icon so Caddy completes Let's Encrypt challenges directly and Cloudflare bot challenges never interfere with AI agent MCP requests or link fetchers.
3. **Install the release binary on the VM:**

```bash
curl -fsSLO https://github.com/wjkoh/ghostbook/releases/latest/download/ghostbook-linux-amd64
curl -fsSLO https://github.com/wjkoh/ghostbook/releases/latest/download/SHA256SUMS
grep ghostbook-linux-amd64 SHA256SUMS | sha256sum -c -
sudo install -m 0755 ghostbook-linux-amd64 /usr/local/bin/ghostbook
```

4. **Configure co-authors and start GhostBook on loopback:** Copy [deploy/authors.example.json](deploy/authors.example.json) to /etc/ghostbook/authors.json and [deploy/ghostbook.service.example](deploy/ghostbook.service.example) to /etc/systemd/system/ghostbook.service, update the domain and title, and enable the service.
5. **Install Caddy and configure HTTPS:** Copy [deploy/Caddyfile.example](deploy/Caddyfile.example) to /etc/caddy/Caddyfile, replace book.example.com with your domain, and reload Caddy.

### Caddy Best Practices for GhostBook

- **Bind GhostBook strictly to loopback:** Run GhostBook with --addr=127.0.0.1:8090 so all public traffic passes through Caddy over HTTPS.
- **Disable proxy buffering on MCP routes:** Keep flush_interval -1 on the MCP route matcher in [deploy/Caddyfile.example](deploy/Caddyfile.example) so Streamable HTTP MCP responses flush immediately.
- **Block debug endpoints at the edge:** Return 404 for /debug paths in Caddy and bind optional --pprof-addr strictly to 127.0.0.1:6060.
- **Disable Caddy's admin endpoint on single-purpose VMs:** Include admin off in the global Caddyfile block unless you need live API reloads.
- **Enforce Host allowlisting and security headers:** Set Strict-Transport-Security and X-Content-Type-Options: nosniff in Caddy, and pass --allowed-hosts=book.example.com to GhostBook.

### Zero-Open-Port Option: Cloudflare Tunnel

If you prefer to host GhostBook on a home server, office Mac mini, or private VM with zero inbound firewall ports open, bind GhostBook to 127.0.0.1:8090 and route a Cloudflare Tunnel via cloudflared directly to http://127.0.0.1:8090. Disable Cloudflare Bot Fight Mode and AI scraper blocking for that hostname so Claude, ChatGPT, and Gemini MCP connectors and link fetchers are not challenged.

### Deployment Templates and Docker

Sample configurations live in the deploy directory:

- [deploy/authors.example.json](deploy/authors.example.json) shows the declarative co-author schema.
- [deploy/Caddyfile.example](deploy/Caddyfile.example) configures automatic HTTPS, HSTS, SSE flush settings for MCP, and blocks /debug paths.
- [deploy/ghostbook.service.example](deploy/ghostbook.service.example) runs GhostBook as an unprivileged systemd service bound to 127.0.0.1:8090.
- [deploy/ghostbook-apply-staged.sh](deploy/ghostbook-apply-staged.sh), [deploy/ghostbook-upgrade.service.example](deploy/ghostbook-upgrade.service.example), and [deploy/ghostbook-upgrade.timer.example](deploy/ghostbook-upgrade.timer.example) implement zero-interruption upgrades that snapshot `book_studio.db`, promote staged binaries during an idle window, and automatically roll back both binary and database if `/healthz` fails.

### Upgrading, Backups & Database Compatibility

GhostBook keeps all canonical book prose in plain Git files (`data/repo/src/*.md`) and operational metadata (co-authors, hashed tokens, audit log, FTS5 index, feedback, editorial timeline) in a single SQLite database (`data/book_studio.db`) tracked with SQLite `PRAGMA user_version`.

- **Check supported schema version:** Run `ghostbook version` (prints `ghostbook vX.Y.Z (schema vN)`) or inspect `schema_version` in `GET /healthz`. When two releases share the same schema version, upgrading or rolling back is a drop-in binary swap with zero database migration.
- **Automatic pre-migration backup:** Whenever a newer binary opens an existing SQLite database with an older `user_version`, GhostBook runs an atomic online SQLite backup (`VACUUM INTO book_studio.db.pre-vN.bak`, mode `0600`) before applying additive transactional migrations.
- **Fail-closed downgrade guard:** If an older binary opens a database whose `PRAGMA user_version` is newer than the binary supports, GhostBook refuses to start rather than risking silent schema corruption.
- **CI backward-compatibility gate:** Every commit and release runs `TestSchemaSQLMatchesCurrentSchemaVersion` (preventing unversioned edits to `internal/store/schema.sql`) and `TestUpgradeCompatibility_*` against frozen legacy SQLite and Git repository fixtures.

To back up, upgrade, or roll back manually on a standalone VM:

```bash
# 1. Create an online SQLite backup before upgrading (safe while running)
sqlite3 /var/lib/ghostbook/data/book_studio.db ".backup '/var/lib/ghostbook/data/book_studio.manual.bak'"

# 2. Swap the binary and restart (or use deploy/ghostbook-apply-staged.sh for idle-window promotion)
sudo install -m 0755 ghostbook-linux-amd64 /usr/local/bin/ghostbook
sudo systemctl restart ghostbook.service
curl -fsS http://127.0.0.1:8090/healthz

# 3. Roll back to a previous binary (if schema_version increased, restore the pre-migration backup while stopped)
sudo systemctl stop ghostbook.service
sudo rm -f /var/lib/ghostbook/data/book_studio.db-wal /var/lib/ghostbook/data/book_studio.db-shm
sudo cp /var/lib/ghostbook/data/book_studio.db.pre-v2.bak /var/lib/ghostbook/data/book_studio.db
sudo install -m 0755 /usr/local/bin/ghostbook.prev /usr/local/bin/ghostbook
sudo systemctl start ghostbook.service
```

A multi-stage [Dockerfile](Dockerfile) is included for single-instance container deployments with a persistent volume:

```bash
docker build -t ghostbook .
docker run -p 127.0.0.1:8090:8090 -v "$(pwd)/data:/data" ghostbook
```

## License and Governance

GhostBook is licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE) for full terms.

This repository is published as a read-only open-source release. GitHub Issues, Discussions, and external pull requests are disabled. You are welcome to use, deploy, and fork GhostBook freely under the Apache 2.0 license.
