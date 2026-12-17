# Clowder Plugins

External CLI harnesses and standalone extensions for [Clowder Air](https://github.com/meow-club/clowder-ai-air).

## Included Plugins

| Plugin | ID | Protocol | Highlights |
|---|---|---|---|
| **iCode** | `icode` | ACP (`icode acp --approval bypass`) | `models/*.yaml` discovery, BYOK API Provider sync, isolated runtime |
| **CodeAgent** | `codeagent` | ACP (`codeagent --acp`) | DevUC OAuth isolated login, enterprise cache model probe, multi-account |
| **Relay Agent** | `relay` | ACP (`relay-acp`) | W3 OAuth isolated login, `config.json` model probe, multi-account |
| [快捷用语](plugins/quick-phrases) | `quick-phrases` | Manifest v2 · composer_toolbar | Search, organize and insert text into the current draft |
| [问题反馈](plugins/feedback) | `feedback` | Manifest v2 · sidebar_nav | Review an environment summary, save drafts and track submission receipts |
| [GenOffice](plugins/genoffice) | `genoffice` | Manifest v2 · content provider | Offline DOCX, PPTX and XLSX previews and tracked DOCX copies |

### Manifest v2 extensions

Use a host with Manifest v2 support. Each directory ships its own manifest,
self-contained HTML entry and font license. Install only the IDs you want.

```sh
clowder plugin install meow-club/clowder-ai-air-plugin --only quick-phrases,feedback,genoffice
```

No build or background process is needed at runtime. To rebuild the committed
entries from source, use Node 24 and a local Chromium browser. Set `CHROME_PATH`
to the browser executable if necessary. The browser tests intercept all requests.

```sh
npm ci
npm run build
npm test
# Or build and test just one surface
npm --prefix plugins/genoffice run build
npm --prefix plugins/genoffice test
```

The build in `scripts/build-plugin.mjs` bundles each page separately. The
iframe cannot import CSS from the parent. `scripts/tier1/tokens.css` and the
selected controls in `primitives.css` come from Air's `web/src/styles`.
When refreshing those styles, check the host theme and UI style query parameters,
light and dark mode, keyboard focus, and the smallest supported split pane.
The embedded Noto Sans SC Variable subset covers UI text. Other glyphs use
local fonts.

## Install & Update

Install all plugins in this collection:

```bash
clowder plugin install meow-club/clowder-ai-air-plugin
```

Install specific plugin(s) only:

```bash
clowder plugin install meow-club/clowder-ai-air-plugin --only icode,relay
# or by subpath:
clowder plugin install https://github.com/meow-club/clowder-ai-air-plugin --path plugins/codeagent
```

Check for updates & upgrade:

```bash
clowder plugin check
clowder plugin update --all
```

Or open **Settings → Plugins** in the Clowder UI to browse discovered plugins, install, toggle, check updates, update, or remove plugins with hot reload.

## Auto-Discovery (No PR Needed)

Any public GitHub repository tagged with the topic **`clowder-plugin`** (containing a valid `clowder-plugin.json` at the root or a `clowder-plugins.json` collection index) is automatically discovered by Clowder-L and shown in **Settings → Plugins → Discover** and `clowder plugin discover`.

The GitHub Actions workflow in this repository refreshes the pre-aggregated index on the `dist` branch (`discover.json`) every 30 minutes; Clowder clients fall back to querying GitHub Search API directly whenever the index is unavailable.

## Writing Your Own CLI Plugin

A plugin is a directory containing `clowder-plugin.json` plus optional `assets/` and an optional language-agnostic hook script/binary:

```text
my-cli/
├── clowder-plugin.json    # Required declarative manifest (schemaVersion: 1)
├── assets/
│   ├── icon.png           # Optional CLI brand icon
│   └── cat-avatar.jpg     # Optional Cat Cafe theme avatar
└── hook.mjs               # Optional executable/script in ANY language (Node, Python, Go, Rust, Shell...)
```

- **Zero-code mode**: Standard ACP CLIs only need `clowder-plugin.json`. Clowder handles ACP execution, `session/new` model probing, library sync (instructions / skills / MCP), file-based isolated accounts, and CLI upgrade hints automatically.
- **Language-agnostic Hook protocol**: Declare `hook.command` (or `hook.commandByOs`) and `hook.actions`. Clowder writes one JSON line to `stdin`:
  ```json
  {"action":"probe_models","pluginId":"...","pluginDir":"...","os":"darwin","binPath":"...","configDir":"...","payload":{}}
  ```
  and reads one JSON line from `stdout`:
  ```json
  {"ok":true,"result":{...}}
  ```
