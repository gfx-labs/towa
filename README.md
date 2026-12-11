<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/logo/towa-dark.svg">
  <img src="assets/logo/towa-light.svg" alt="towa" width="96">
</picture>

# towa

towa ([insp.](https://boogiepop.fandom.com/wiki/Towa_Organization)) is an acp-based coding harness, primarily inspired by https://github.com/1jehuang/jcode, https://github.com/vercel-labs/fx, and https://github.com/earendil-works/pi

it is designed to be run in autonomous harness swarms and workflows in a single-turn, or orchestrated multi-turn settings. its low-memory footprint makes it ideal for a one-session-per-sandbox type workload

towa comes with no built-in ui. the only way to speak with it is the acp protocol, over stdio or socket.

for use on desktop, try [wist](https://github.com/gfx-labs/wist), our acp native cli/tui client.

there are a large amount of configuration keys, everything configurable through ENV, cli, or file.

these are meant to be set per run by a caller, another llm/program/scheduler/whatever.

for instance, ask your llm to setup a provider with you, and then run a turn using wist or acpx or another light weight acp cli client.

## install

with nix:

```sh
nix profile install github:gfx-labs/towa
nix run github:gfx-labs/towa -- --help   # without installing
```

or in a flake: `inputs.towa.url = "github:gfx-labs/towa";`, then `towa.packages.${system}.default`.

the package is one static binary for x86_64-linux, aarch64-linux and aarch64-darwin (Windows is built separately via Go or releases). it brings no tools with it: on linux and macos the model runs `bash`, `rg` and `find` from the `PATH` towa is started with; on windows it runs `powershell` (`pwsh`, falling back to `powershell.exe`) and also exposes `bash` when Git Bash (Git for Windows) is installed.

with go 1.27.3: `go install github.com/gfx-labs/towa/cmd/towa@latest`.

or download a static binary from the [latest release](https://github.com/gfx-labs/towa/releases/latest), built for linux amd64, linux arm64, darwin arm64, darwin amd64, windows amd64 and windows arm64, with `checksums.txt`:

```sh
curl -fsSLO https://github.com/gfx-labs/towa/releases/latest/download/checksums.txt
file=$(grep linux_amd64 checksums.txt | awk '{print $2}')
curl -fsSLO "https://github.com/gfx-labs/towa/releases/latest/download/$file"
sha256sum -c --ignore-missing checksums.txt && tar -xzf "$file"
```

releases are tagged `vX.Y.Z` by release-please. pin one with `/vX.Y.Z` on the flake url (`github:gfx-labs/towa/vX.Y.Z`) or `@vX.Y.Z` with go install.

## key features

- like jcode, built to run many sessions per host. one process can serve many connections over stdio, a unix socket or tcp with mtls. an idle session wakes no goroutine.
- claude and codex subscription support, along with chat completions and responses api.
- models are one ordered list of `provider:account/model#effort` entries, comma separated as a flag. on a rate limit, exhausted quota, auth failure or overload the next entry in the list takes the request, and the client is told. when the entry that takes over after a rate limit answers, the session switches to it, and its later requests start there. entries expanded from one `provider:model` share its name, so a switch between their accounts lasts for the turn only.
- a proxy can hold the credentials. the harness sends a placeholder and never sees the token, every http client honours `HTTPS_PROXY`, and `towa hosts` prints each host the config will contact, for an egress allowlist.
- an session log is append-only, with reactive compression which compaction adds a summary and deletes nothing, so `conversation_search` can still read what was compacted away, and a parent can read its subagents' sessions.
- a tool result over the token budget comes back as a summary with its size. the model asks again to get all of it.
- mcp servers sit behind one `mcp` tool with list, search and call, so their schemas stay out of the prompt. a server the client adds for the session gets its tools by name. the client can also serve one itself over the acp connection (`"type": "acp"`, `mcp/message`), with no second process or endpoint.
- every config key is a flag in `--help`, and can be set in a yaml file or the environment. an invalid value is an error, never a silent fallback.
- a large amount of levers for selecting custom injected context for the run from different paths.
- hooks, per-turn limits and opentelemetry traces, metrics and logs, are all config

## session forks

`session/fork` copies a saved conversation. By default, towa adds a system block asking the
model to answer in the fork without continuing the original task. To change this, set
`fork.prompt` in config. An explicit empty string (`prompt: ""`) disables the block.
Set `fork.read_only: true` to reject tools that are not classified as read-only. It defaults
to `false`, so forks can still be used to branch off and keep working.

A fork request can override either setting independently. For example, this creates a
read-only fork without adding a system block:

```json
{"sessionId":"SOURCE_SESSION_ID","cwd":"/work","mcpServers":[],"_meta":{"towa":{"fork":{"prompt":"","readOnly":true}}}}
```

The effective settings are saved with the fork and survive load and resume. A fork of a fork
uses current defaults and its own overrides. A client `systemPrompt` still applies in its
requested mode, and the fork block comes after all other system blocks.

`dropTurns` leaves the source's last turns out of the fork, which rewinds the conversation
without changing the source. A turn starts at a prompt the client sent; messages towa writes
during a turn, such as a report of ended background commands, belong to that turn and are not
shown on load. `"dropTurns": 2` keeps everything before the second-to-last prompt. At least
one turn must stay, and files the dropped turns changed are not restored.

Clients can detect support in the `initialize` result at
`agentCapabilities.sessionCapabilities.fork._meta.towa.fork`. The fields `prompt`,
`readOnly` and `dropTurns` are all `true` to indicate support, not to report the configured
defaults.

## funny numbers

as a result of doing very little, towa is rather lightweight.
- one process with one empty session measured <40 MB, with new empty sessions costing <64kb.
- 20 sessions each doing 5 turns is benchmarked consumes ~25mb
- idle sessions not in turn use almost no measurable cycles
