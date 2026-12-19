# AGENTS.md

Operational guardrails for AI coding agents working in `wjkoh/ghostbook`.

## Hard Boundaries

- **Zero real PII:** Never commit real personal names, emails, tokens, API keys, or private organization names in code, tests, fixtures, or docs. Use synthetic fixtures only.
- **Pure Go offline `-race` tests:** Keep unit and integration tests deterministic, offline, and passing under `CGO_ENABLED=1 go test -race -count=1 ./...`.
- **Web standards & Biome:** All JavaScript and CSS edits under `internal/renderer/assets/` must pass `biome check` and W3C HTML/CSS validation (`TestWebStandards_`).
- **Security guardrails:** Never weaken `internal/policy`, CSP headers, or secret-handling checks.

## `/graph` UI Visual QA Requirement

Every PR that modifies `/graph` templates, CSS, or `internal/renderer/assets/graph.js` must run visual QA against the large demo graph (`ghostbook demo --large`, 135 entities and 200+ edges) across all three layout modes:

1. **Force (`cose`):** Average rendered edge length must be at least `4.5x` the average rendered node diameter.
2. **Hierarchical (`breadthfirst`):** Rendered bounding box height must cover at least `45%` of the canvas height (no flat ribbon collapse).
3. **Concentric (`concentric`):** Rendered graph must fit cleanly inside the canvas with a balanced aspect ratio and zero clipped nodes.

Run the automated headless Chrome regression suite before opening a PR:

```bash
go test -race -count=1 -v -run 'TestBrowserEndToEnd_(GraphLargeSkewedLayoutsAndControls|LargeGraphVisualQA)' ./internal/server
```
