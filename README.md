# Clowder Plugins

External CLI harness plugin collection for [Clowder-L](https://github.com/meow-club/clowder-ai-air).

## Included Plugins

| Plugin | ID | Protocol | Highlights |
|---|---|---|---|
| **iCode** | `icode` | ACP (`icode acp --approval bypass`) | `models/*.yaml` discovery, BYOK API Provider sync, isolated runtime |
| **CodeAgent** | `codeagent` | ACP (`codeagent --acp`) | DevUC OAuth isolated login, enterprise cache model probe, multi-account |
| **Relay Agent** | `relay` | ACP (`relay-acp`) | W3 OAuth isolated login, `config.json` model probe, multi-account |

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
