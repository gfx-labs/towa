# towa

A Go coding agent that speaks ACP. Go 1.27.3, module `github.com/gfx-labs/towa`.

- Check: `go build ./... && go vet ./... && go test -race ./... && golangci-lint run ./...` (golangci-lint v2.15.0, config `.golangci.yml`). `mise install` provides both tools.
- Linux, macOS and Windows are supported. `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` and `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...` (alongside native `CGO_ENABLED=0 go build ./...`) must pass, and platform-specific code goes in `_linux.go`, `_darwin.go`, `_windows.go` or `_unix.go` files. Linux and macOS expose `bash`, `bash_output` and `bash_stop`; Windows exposes `powershell`, `powershell_output` and `powershell_stop` (`pwsh`, falling back to `powershell.exe`), and also exposes `bash`, `bash_output` and `bash_stop` when Git Bash (Git for Windows) is installed.
- Packages live in `src/`, in eleven groups: `config`, `transcript`, `support`, `auth`, `provider`, `sidecar`, `store`, `prompt`, `tools`, `agent`, `cli`. A group imports only the groups before it in that list. Put a new package in the group it belongs to, not at the top of `src/`. No `internal/`. There is no `pkg/` directory. Make one when a caller outside this repository needs a package, and move only that package.
- `flake.nix` and `nix/package.nix` build the binary with Nix. `vendorHash` in `nix/package.nix` is the hash of the modules in `go.sum`: after a change to `go.mod` or `go.sum`, set it to `lib.fakeHash`, run `nix build .#towa`, and copy the hash the error prints. CI does not build the flake, so run `nix build .#towa && nix flake check` by hand after such a change or a change to either file.
- `cmd/towa/main.go` only calls `src/cli`. The binary is `towa`. Commands, flags and wiring go in `src/cli`.
- `src/agent/engine` has the sessions and everything a client can do with them, without knowing the client's protocol. `engine.Host` is one per process and `engine.Conn` one per connection. A package that serves a protocol version implements `engine.Client` and turns requests into calls on `Conn` and `Session`: `src/agent/enginev1` does it for ACP v1. Behaviour that another version would need too goes in the engine. Protocol types stay in `enginev1`, and lint rejects them elsewhere but in the tests of `src/cli`.
- ACP types and the JSON-RPC connection come from `github.com/gfx-labs/go-acp` (imported as `acp`). A change to the schema, the generator or the connection goes there, then a new go-acp tag here.
- Keep the dependency list short. Give the reason for a new dependency in the commit message.
- Limits come from configuration, a protocol or a measurement, never an unexplained constant. Report an invalid state as an error. Do not truncate, clamp or fall back silently.
- Tests use testify. Provider tests replay recorded real responses, and tool tests run the tool against real files and a real shell. No mocked providers, and no hand-written stand-in for a recording. Live checks run by hand behind an env flag. A recording that needs a local model is made from `openai/gpt-oss-20b` on an OpenAI-compatible server that takes no key (LM Studio), through an account of kind `none`. Recordings made earlier from `llama3.2:3b` stay until their request changes.
- A test checks behaviour a caller can see. Do not write one that fails when prompt, tool description or message wording changes, that compares a constant or default with a copy of it, that restates what Go or a library does, or that only proves an unexported helper to its author. Do not keep a recording that holds towa's own system prompt or tool list: every wording change would need it recorded again. Do not add an exported function or counter that only a test calls.
- Commits go straight to master. The subject is a conventional commit (`feat: ...`, `fix(scope): ...`, `feat!: ...` for a breaking change), which release-please reads to pick the next version and write the changelog. Use `feat`, `fix`, `perf`, `refactor`, `docs`, `test`, `ci`, `build`, `chore` or `revert`, and start the summary with a lower-case letter. A PR is squash-merged and its title is the commit subject, so the title follows the same rule.
- Releases: release-please keeps one release PR open with the next 0.x version and `CHANGELOG.md`. Merging it tags `vX.Y.Z`. Do not tag or edit the changelog by hand.
- Nothing depends on towa yet. Change a format outright: no migration, no compatibility path, and no note or test about the old format or data stored under it.
- Plain names, short comments explaining why, no marketing language.

## JSON

Use `encoding/json/v2` and `encoding/json/jsontext`. Lint rejects `encoding/json`. Measured on Go 1.27.3:

- A nil slice encodes as `[]` and a nil map as `{}`. Use `omitzero` to leave a field out. `omitempty` leaves out only a value that encodes as empty JSON, so a zero number stays.
- Member names match by exact case. Unknown members are accepted unless `json.RejectUnknownMembers(true)` is passed. A duplicate member name and invalid UTF-8 are errors.
- `time.Duration` has no default encoding and fails to marshal. Store a duration as a number with its unit in the field name.
- The text of an error changes between runs on purpose. Match errors with `errors.As`, never by text.
- Raw JSON is `jsontext.Value`. Write to a stream with `json.MarshalWrite` and read successive values with `json.UnmarshalDecode`, so that a message is not held twice.

## Buffers

Use `github.com/valyala/bytebufferpool` for a buffer that lives for one message: an encoded wire message, an SSE event, a tool's output while it is assembled. `Get`, then `defer Put`, and keep no reference to the bytes after `Put`. Do not pool a buffer that lives as long as a session. A change that pools a hot path comes with a before and after benchmark (`-benchmem`) in its note.

## HTTP

Every HTTP client comes from `src/support/httpclient`, which takes the proxy from the environment and trusts the system certificate pool. towa runs in places where a proxy is the only way out and holds the credentials. Lint rejects `http.Transport`, `http.DefaultTransport`, `http.DefaultClient` and `http.Get` and its siblings elsewhere. Lint sees only this repo's code: a dependency that makes its own client is covered by the test that runs a turn through a proxy.
