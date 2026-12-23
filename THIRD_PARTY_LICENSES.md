# Third-Party Embedded Assets & Licenses

GhostBook itself is licensed under the Apache License, Version 2.0 (see [LICENSE](./LICENSE)).

To guarantee zero external CDN requests, strict Content-Security-Policy compliance, and identical cross-platform typography inside a single static binary, GhostBook embeds the following permissively licensed third-party assets under `internal/renderer/assets/vendor/`, verified by [`VENDOR_CHECKSUMS.sha256`](./VENDOR_CHECKSUMS.sha256):

| Component | Path | License | Upstream Project |
| :--- | :--- | :--- | :--- |
| **Literata** (Latin variable woff2) | `internal/renderer/assets/vendor/fonts/literata-*.woff2` | SIL OFL-1.1 | [googlefonts/literata](https://github.com/googlefonts/literata) |
| **Noto Serif KR** (400 Regular & 700 Bold, KS X 1001 2,350 Hangul syllables + Jamo & CJK punctuation subset woff2, instantiated from `NotoSerifKR[wght].ttf`) | `internal/renderer/assets/vendor/fonts/noto-serif-kr-*.woff2` | SIL OFL-1.1 | [google/fonts (ofl/notoserifkr)](https://github.com/google/fonts/tree/main/ofl/notoserifkr) |
| **Source Sans 3** (Latin variable woff2) | `internal/renderer/assets/vendor/fonts/source-sans-3-normal.woff2` | SIL OFL-1.1 | [adobe-fonts/source-sans](https://github.com/adobe-fonts/source-sans) |
| **Pretendard** v1.3.9 (400 Regular, 600 SemiBold & 700 Bold, official KS X 1001 `woff2-subset`) | `internal/renderer/assets/vendor/fonts/pretendard-*.woff2` | SIL OFL-1.1 | [orioncactus/pretendard (v1.3.9)](https://github.com/orioncactus/pretendard/releases/tag/v1.3.9) |
| **JetBrains Mono** (Latin variable woff2) | `internal/renderer/assets/vendor/fonts/jetbrains-mono-*.woff2` | SIL OFL-1.1 | [JetBrains/JetBrainsMono](https://github.com/JetBrains/JetBrainsMono) |
| **KaTeX** (CSS, JS, auto-render, fonts) | `internal/renderer/assets/vendor/katex/` | MIT | [KaTeX/KaTeX](https://github.com/KaTeX/KaTeX) |
| **Mermaid** (diagram renderer) | `internal/renderer/assets/vendor/mermaid/` | MIT | [mermaid-js/mermaid](https://github.com/mermaid-js/mermaid) |
| **Scalar API Reference** (OpenAPI UI) | `internal/renderer/assets/vendor/openapi/` | MIT | [scalar/scalar](https://github.com/scalar/scalar) |

## Go Module Dependencies

Go runtime dependencies (including Goldmark, Chroma v2, goldmark-highlighting v2, ConnectRPC, go-git, MCP Go SDK, and modernc SQLite) are declared in [`go.mod`](./go.mod) and cryptographically verified via [`go.sum`](./go.sum) and the Nix `vendorHash` in [`flake.nix`](./flake.nix).
