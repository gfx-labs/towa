# Changelog

## [0.16.0](https://github.com/gfx-labs/towa/compare/v0.15.0...v0.16.0) (2026-12-28)


### Features

* background work goes on while the client sends the next prompt ([98f6f07](https://github.com/gfx-labs/towa/commit/98f6f079a722f9f2a62940dc3988e0d2f0a9dd97))
* **subagent:** background subagents and messages between parent and child ([83370ad](https://github.com/gfx-labs/towa/commit/83370ad3f9ca2c4f2ed9f6e938e97ecebcaec5f4))


### Bug fixes

* a permission request carries the call's arguments as JSON ([3037994](https://github.com/gfx-labs/towa/commit/3037994b8f5ba0e3c25b237bc52a77daec67c39e))
* **subagent:** keep the parent session's model when a subagent falls back ([3f753bf](https://github.com/gfx-labs/towa/commit/3f753bf8bae3624f98205d817c58467f5f038bfc))
* **subagent:** run the subagent calls of one response at the same time ([ddf19ab](https://github.com/gfx-labs/towa/commit/ddf19ab29e2e002bb776ffb4d07be89013f3d293))

## [0.15.0](https://github.com/gfx-labs/towa/compare/v0.14.1...v0.15.0) (2026-12-18)


### ⚠ BREAKING CHANGES

* a client that omits a required field such as sessionId, or sends it empty, is answered with -32602.

### Features

* move to go-acp v0.4.0 ([53c6186](https://github.com/gfx-labs/towa/commit/53c6186661257e40e1307ee6560d2b6bd94ffb95))

## [0.14.1](https://github.com/gfx-labs/towa/compare/v0.14.0...v0.14.1) (2026-12-18)


### Bug fixes

* **nix:** update vendorHash for go-acp v0.3.0 ([83d8b2c](https://github.com/gfx-labs/towa/commit/83d8b2cb35778eac12651e7c95c57f01206e9e0b))

## [0.14.0](https://github.com/gfx-labs/towa/compare/v0.13.0...v0.14.0) (2026-12-18)


### ⚠ BREAKING CHANGES

* move to go-acp v0.3.0 and report token usage as token_usage updates

### Features

* move to go-acp v0.3.0 and report token usage as token_usage updates ([580f96a](https://github.com/gfx-labs/towa/commit/580f96a9512203caf1fbcc8b4e4493ae7560dbc6))
* switch the session's model to the entry that answered after a rate limit ([a4d05f2](https://github.com/gfx-labs/towa/commit/a4d05f27023dde978bb0de4acab15c3a291ccf11))


### Bug fixes

* **models:** skip entries whose account model list failed to load when fallback can run ([#36](https://github.com/gfx-labs/towa/issues/36)) ([bdefcbb](https://github.com/gfx-labs/towa/commit/bdefcbb3ae35f8de245f0a3810d2ac1b4e24404d))

## [0.13.0](https://github.com/gfx-labs/towa/compare/v0.12.0...v0.13.0) (2026-12-11)


### Features

* **router:** stay on the entry that answered after a rate limit ([b1f7dc2](https://github.com/gfx-labs/towa/commit/b1f7dc26cd26baf575a4802162d81508040018af))
* **usage:** show each subscription login's email, redacted ([0f9b7b2](https://github.com/gfx-labs/towa/commit/0f9b7b2bc941fd497ca3b10fb9eb40ecfe47e940))

## [0.12.0](https://github.com/gfx-labs/towa/compare/v0.11.0...v0.12.0) (2026-12-10)


### Features

* **fork:** leave out the last turns with dropTurns ([bd49f85](https://github.com/gfx-labs/towa/commit/bd49f85f233e34c478835f8b49a6a5677cf5430b))


### Bug fixes

* **extras:** make batch tool schema deterministic ([8d04c78](https://github.com/gfx-labs/towa/commit/8d04c788306ce8be66fe59cf52874da8785d8750))
* **loop:** run a tool call whose name differs only in case ([e1a95db](https://github.com/gfx-labs/towa/commit/e1a95dba999ff015865fe3aae78dcdc10e88ee18))


### Documentation

* add the towa logo (とうわ mark) in light, dark and auto variants ([0e69def](https://github.com/gfx-labs/towa/commit/0e69defaab6f89bd6c440669c8e7a534b401fa3f))
* **logo:** join the dash to the curl ([7d1c699](https://github.com/gfx-labs/towa/commit/7d1c699bc315351c266e7fcffb6ba31357718e52))

## [0.11.0](https://github.com/gfx-labs/towa/compare/v0.10.0...v0.11.0) (2026-12-08)


### Features

* add windows and powershell support ([#30](https://github.com/gfx-labs/towa/issues/30)) ([2f12c1e](https://github.com/gfx-labs/towa/commit/2f12c1e6d8ccd3fcdcf8485b96b8b46075ca9754))


### Bug fixes

* **release:** put the binary at the top of release archives ([#32](https://github.com/gfx-labs/towa/issues/32)) ([0cef521](https://github.com/gfx-labs/towa/commit/0cef5216373172b56150693356afdbd680ca6f2d))

## [0.10.0](https://github.com/gfx-labs/towa/compare/v0.9.0...v0.10.0) (2026-12-06)


### Features

* **session:** configurable fork prompt and read-only forks ([#27](https://github.com/gfx-labs/towa/issues/27)) ([bf34355](https://github.com/gfx-labs/towa/commit/bf3435505aae64ee909098c056ad6d65e19cd4dc))

## [0.9.0](https://github.com/gfx-labs/towa/compare/v0.8.0...v0.9.0) (2026-11-18)


### ⚠ BREAKING CHANGES

* **store:** store new session logs uncompressed by default

### Features

* reload the configuration while serving, for open sessions too ([57777be](https://github.com/gfx-labs/towa/commit/57777be63d9b05d1cabde9495e32b0055e960b53))
* **session:** open a session in one process at a time ([9fd1a39](https://github.com/gfx-labs/towa/commit/9fd1a398947c1431b5375dbf959adedf909f5a8e))
* **store:** store new session logs uncompressed by default ([4a756e4](https://github.com/gfx-labs/towa/commit/4a756e418f16b14d2690af7a60dfd7f3d9f962ef))


### Bug fixes

* **store:** encode compressed logs one at a time again ([8bfca3b](https://github.com/gfx-labs/towa/commit/8bfca3b9bc957a13edfa426da391cb3844d95ae2))


### Performance

* **store:** read plain logs through pooled buffered readers ([00ab688](https://github.com/gfx-labs/towa/commit/00ab6882cca28dfe61df1b37f57f2fab038a8c0d))

## [0.8.0](https://github.com/gfx-labs/towa/compare/v0.7.0...v0.8.0) (2026-11-18)


### Features

* support OpenAI hosted image generation over ACP ([#23](https://github.com/gfx-labs/towa/issues/23)) ([08927c0](https://github.com/gfx-labs/towa/commit/08927c05b7600edc96926d9e421a7723c94c18ba))


### Performance

* **chat:** decode every stream chunk into one reused value ([2870600](https://github.com/gfx-labs/towa/commit/28706007ba36ed5c8cc109e5cc9e16707180ef23))
* **chat:** stop boxing message content on encode ([eda4bac](https://github.com/gfx-labs/towa/commit/eda4baca4d8c6037607dfeeb0920ff2a03c5e1ec))
* **chat:** write each message into the body as it is built ([2d2baf9](https://github.com/gfx-labs/towa/commit/2d2baf9d89ce33672bcdb591aff4d2956e270fcf))
* cut a turn's allocations on a long session by a fifth ([a3e6bc5](https://github.com/gfx-labs/towa/commit/a3e6bc5ed12c5e3976007b76be3c6a7dec538f07))
* **loop:** build each request's items in the list of the one before ([4196968](https://github.com/gfx-labs/towa/commit/419696876b9be0df97e6b544d1398b0898bdbca6))
* **loop:** keep a session's history in memory between turns ([d4fddab](https://github.com/gfx-labs/towa/commit/d4fddabecbd620a5c3337073b76fffd5dddaa3d6))
* **loop:** send stream updates without a slice or context per event ([a625c61](https://github.com/gfx-labs/towa/commit/a625c61b16699cddd6bbbfe2e7d715c137f0cc0a))
* **store:** decode a log's lines with one reused decoder and entry ([f11d66d](https://github.com/gfx-labs/towa/commit/f11d66dd9154afc8df2e60c623e6343371bab1a4))
* **store:** let compressed logs decode in parallel, one per CPU by default ([3d8aacb](https://github.com/gfx-labs/towa/commit/3d8aacbc2d44c269cfd2bb9a8c2ca2d53c818f0b))

## [0.7.0](https://github.com/gfx-labs/towa/compare/v0.6.0...v0.7.0) (2026-11-17)


### Features

* **anthropic:** send cc_entrypoint=towa in the billing block ([ce4eacf](https://github.com/gfx-labs/towa/commit/ce4eacf5a9c615b0e2ce1cefd729aae8448066ca))


### Bug fixes

* **auth:** offer only logins a model uses, and report a missing API key as a request error ([717acb1](https://github.com/gfx-labs/towa/commit/717acb13e7a482caea83bd358960ba087c4ad326))


### Performance

* **agentctx:** intern context file text and system prompt blocks ([925a6ee](https://github.com/gfx-labs/towa/commit/925a6eebd9824207c5235b0f892797672375b3ee))
* **anthropic:** sign the billing token in place without copying the body ([56b0616](https://github.com/gfx-labs/towa/commit/56b0616ac034a320fcd8af428bd163e473338b01))
* **loop:** build a request's conversation in one pass over its own list ([ac2a1ba](https://github.com/gfx-labs/towa/commit/ac2a1ba012d30083163e072cd41319d2e9fa59a0))
* **shell:** pool the 64 KB read buffer of a command's output ([7b75230](https://github.com/gfx-labs/towa/commit/7b75230f6d418e5c846f9de8d2acab53f9e27ff2))

## [0.6.0](https://github.com/gfx-labs/towa/compare/v0.5.1...v0.6.0) (2026-11-16)


### Features

* **auth:** offer a login per provider on a fresh install and answer authenticate ([#15](https://github.com/gfx-labs/towa/issues/15)) ([ba59953](https://github.com/gfx-labs/towa/commit/ba59953abd1d33b20a64d22cde4e37343b633c2a))
* **tools:** name the file or command in tool call titles ([0cc3f67](https://github.com/gfx-labs/towa/commit/0cc3f674184651dc982fd5bfa0402baee84bea7c))

## [0.5.1](https://github.com/gfx-labs/towa/compare/v0.5.0...v0.5.1) (2026-11-15)


### Bug fixes

* **prompt:** load a skill only when the task needs it, and not again while it is in the conversation ([3be9af5](https://github.com/gfx-labs/towa/commit/3be9af5720dfba489d6dd16e8ef2950055a83206))

## [0.5.0](https://github.com/gfx-labs/towa/compare/v0.4.0...v0.5.0) (2026-11-15)


### Features

* **acp:** name the model in usage updates ([#8](https://github.com/gfx-labs/towa/issues/8)) ([61bab58](https://github.com/gfx-labs/towa/commit/61bab58116e11f7a38436fae924154c97d476a5d))


### Bug fixes

* **batch:** accept a sub-call tool named in the functions namespace ([ab95343](https://github.com/gfx-labs/towa/commit/ab95343763b59ef8b60c36b706140ea732d1042b)), closes [#11](https://github.com/gfx-labs/towa/issues/11)
* **loop:** report a job started inside a batch under the batch's tool call ([502d2cf](https://github.com/gfx-labs/towa/commit/502d2cf514d1cdd1fa70413f420cb0bf0b206a53)), closes [#13](https://github.com/gfx-labs/towa/issues/13)
* **tools:** do not count trimmed trailing whitespace as output left out ([cccadc9](https://github.com/gfx-labs/towa/commit/cccadc9fae44c69096bcfc18e0c7cbaa4d7d6fa1)), closes [#12](https://github.com/gfx-labs/towa/issues/12)

## [0.4.0](https://github.com/gfx-labs/towa/compare/v0.3.1...v0.4.0) (2026-11-15)


### Features

* **mcp:** serve a client-provided MCP server over the ACP connection ([2b391a0](https://github.com/gfx-labs/towa/commit/2b391a06170decbda54fc01c1a305f7e6daf4c51))

## [0.3.1](https://github.com/gfx-labs/towa/compare/v0.3.0...v0.3.1) (2026-11-14)


### Bug fixes

* **loop:** send a request again when the provider cuts its response off mid-stream ([6949c9e](https://github.com/gfx-labs/towa/commit/6949c9e2d38dc85d20e5eeb9222993f6e89c21db))
* **loop:** send the session's cumulative cost in usage_update ([d0c2c16](https://github.com/gfx-labs/towa/commit/d0c2c16d8f531d2fa2709f0040356cf38e4a287a))
* **tools:** tell the model to wait for a background job with bash_output block ([708a6c4](https://github.com/gfx-labs/towa/commit/708a6c4d318fc3bc68ab25e10dadeddde3d60801))

## [0.3.0](https://github.com/gfx-labs/towa/compare/v0.2.0...v0.3.0) (2026-11-14)


### Features

* **tools:** run bash commands in the background, and keep the turn open until they end ([f6fd95e](https://github.com/gfx-labs/towa/commit/f6fd95e3aa317e2e4e3068cacf09739d5c588de3))
* **tools:** take one edit as old_string and new_string beside edits ([5bba92c](https://github.com/gfx-labs/towa/commit/5bba92c7eee5777850e51f69819936b3194a7ce6))


### Bug fixes

* **tools:** tell the model the configured bash and read limits ([b092789](https://github.com/gfx-labs/towa/commit/b092789cab38c0a257d56b014221a7f91d6b9c68))


### Documentation

* delete the in-repo docs directory ([c0f03ea](https://github.com/gfx-labs/towa/commit/c0f03ea3b55f6c1b8c6e83c7e8feaaa196ce62eb))

## [0.2.0](https://github.com/gfx-labs/towa/compare/v0.1.2...v0.2.0) (2026-11-14)


### Features

* **acp:** embedded context, retry notices, MCP elicitation, terminal auth ([f5a9ae9](https://github.com/gfx-labs/towa/commit/f5a9ae97ebfe19155495237b8e3cd895c9b39369))
* **anthropic:** sign OAuth requests with Claude Code's cch ([c97012c](https://github.com/gfx-labs/towa/commit/c97012c4bb9fbde08f09ea4d2e87d624f83d5106))
* **models:** select a model without its account and expand provider:*/model to every account ([cda21d9](https://github.com/gfx-labs/towa/commit/cda21d991c4e918ade157d7040c8020fc5a47515))
* **session:** reasoning_effort config option ([bf49cc2](https://github.com/gfx-labs/towa/commit/bf49cc20d0df130e66917c6fd304906c27eb48aa))

## [0.1.2](https://github.com/gfx-labs/towa/compare/v0.1.1...v0.1.2) (2026-11-13)


### chore

* release 0.1.2 ([fac42d7](https://github.com/gfx-labs/towa/commit/fac42d7e191772fa68174d4804e175bfd69ec5eb))

## [0.1.1](https://github.com/gfx-labs/towa/compare/v0.1.0...v0.1.1) (2026-11-13)


### Documentation

* conversation search over full history, argument repair, prompt sections, entry ids ([d177d5c](https://github.com/gfx-labs/towa/commit/d177d5c39a73f7f9ab31ac68a6b85cbdf98a4a9f))
* embeddings sidecar, jev decisions, built-in web search, jcode-style oauth identity ([6c824e7](https://github.com/gfx-labs/towa/commit/6c824e75958ca1e815cff033292d50c23f146ed7))
* initial design from Q&A rounds ([4966782](https://github.com/gfx-labs/towa/commit/496678201028acbcff7ef76fe3144026a54bc432))
* install from the public repository ([c9679bf](https://github.com/gfx-labs/towa/commit/c9679bfb18473e8c9cd480b7ca69b844a53bd777))
* mark the per-process memory figure as unmeasured, fix the test repeat count ([d166475](https://github.com/gfx-labs/towa/commit/d166475c776da2ac26cd752393b2ef0a72bd9045))
* own ACP layer generated from the pinned schema, Pi ideas under consideration ([d98ca09](https://github.com/gfx-labs/towa/commit/d98ca093ec3003f7bfe6a6af38aa5b68e2eb9c7e))
* recommend TEI as embeddings sidecar ([c46b726](https://github.com/gfx-labs/towa/commit/c46b7260ab93717820e2c79de570813af9a96df4))
* record core interface decisions from round 6 ([c2d4b02](https://github.com/gfx-labs/towa/commit/c2d4b02577513e37b2b636bbe44532b722645715))
* record Go conventions and CLI configuration integration ([e5670c7](https://github.com/gfx-labs/towa/commit/e5670c790c1c518a966d9624f73837d7408fa598))
* record testing, workflow and upstream pin decisions from round 7 ([f7c0c75](https://github.com/gfx-labs/towa/commit/f7c0c7514b65ac28253e4ed2782bf355b39101e0))
* use the ACP methods acp-go-sdk v0.13.5 defines for model switching and usage ([1f6e3ea](https://github.com/gfx-labs/towa/commit/1f6e3eaec1ad675f309006205dd2151d5129f54b))
