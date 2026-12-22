# LazyMind Workflow for DeepSeek Harness

LazyMind distributes this precompiled bundle with its connector. Connect DeepSeek Harness from LazyMind to install the selected release, configure MCP and create a private pairing file. A fresh installation with no selected or retained release selects the bundled release on first connection. LazyMind Desktop connects the Desktop and Web profiles through DSH's installer.

The supported SDK baseline is DSH 0.1.6-alpha.1. The Node Host adapter uses scoped tools, lifecycle gates and SessionController; the browser adapter opens the default panel for the current chat’s Core binding and projects standard tool events into historical cards. It never appends a custom `lazymind-workflow/open` event and never reads DSH's signing credentials.

DSH 0.2.2-rc.2 removed `agents.isOwnedBy`. The adapter uses
`subagents.rootOf` on that host and retains the registry ownership API for older
hosts. Ordinary Session forks remain independent; delegated sessions without a
live runtime owner cannot acquire an independent Workflow binding. The plugin
accepts Cordis 4.0.2, 4.1.x and 4.2.x.

DSH 0.3.0-rc.2 replaces `tools.schemas()` with `tools.getAll()`. The native
registry lists definitions directly. The PTC registry lists only `run_code`,
so the adapter checks for the internal `selectRoot` accessor and reads the
selected registry's `bindings()`. If the API is unavailable or registration
fails, the plugin reports the issue in its heartbeat and blocks unwrapped
workflow calls in the affected session. Ordinary chat and other tools remain
available. A new step or heartbeat retries registration. Existing workflow
review and pause decisions still apply.

Workflow approval, execution fencing and delivery intent live in Core. The local Bridge authenticates the plugin with a scoped pairing file and relays protocol messages. `concludeTurn` is used only on successful results; already granted workers can drain, including their required structured output. Delivery uncertainty is reconciled against standard host input records and is not blindly retried.

## Shared integration

`../workflow-agent-core` owns protocol parsing, binding restoration, runtime
coordination, delivery and Panel state. `src/host.ts` wires DSH hooks;
`src/host-adapter.ts` translates its session, history and goal APIs, and
`src/events.ts` normalizes DSH tool events. The shared library is bundled into
this plugin, so installation still uses a single archive. No MCP proxy or extra
service is introduced. Shared SDK-free contract tests run with the DSH suite.

## DSH Adapter capabilities and limits

| Capability | DSH implementation | Limit |
| --- | --- | --- |
| Wake a Controller session | `SessionController.prompt` queues input with the HostAction ID as `requestId`. | The receipt means the application accepted the input, not that the Agent ran it. |
| Reconcile uncertain input | `SessionController.follow/page` searches persisted user messages for the same `rpcId`. | No matching durable input means the result stays unknown; the Adapter does not resend. |
| Check queued input at execution time | `agent/pre-step` reads the current action and Control before the queued input starts. | Core remains the final authority for Workflow MCP operations. |
| Cancel an owned run | Shared coordination checks Workflow ownership, then calls `SessionController.cancel({ sessionId })`. | DSH's call targets the session, without an expected turn ID. It cannot atomically reject a cancellation if a different turn takes over between the ownership check and the application's handling of the call. |

These are properties of this DSH Adapter and SDK integration, not requirements
imposed on other external Agent applications.

## Build and validate

From this directory, run `pnpm install --frozen-lockfile`, `pnpm typecheck`, `pnpm test` and `pnpm bundle`. Run the shared runtime tests with `pnpm exec vitest run --root ../workflow-agent-core`. Commit the source and compiled JavaScript together. CI verifies both entry points from the staged archive.

The desktop and local build scripts stage the DSH archive and manifest in `workflow-connectors/dsh` beside the LazyMind executable. For a standalone Go CLI, build the plugin as above and stage only the DSH sidecar by running `pnpm stage-connectors /absolute/path/to/cli/directory --dsh-only` from this directory.

Deploying a new LazyMind Desktop release selects the Connector version bundled with that deployment. Fully quit DeepSeek Harness and use Reconnect in the installation guide to apply the selected release, then restart DeepSeek Harness and check the connection. Reconnecting keeps the selected release, profile settings and pairing.

## Configuration

The connector writes `connectorConfig` (an absolute connection record path) and `command` (the installed LazyMind CLI) into the user-layer override. MCP receives the same record through `LAZYMIND_CONNECTOR_CONFIG`. The record references the LazyMind home, DSH profile and pairing.

The Node host runs `internal connection resolve` to read current credentials and validate the account and pairing. It checks for changes every three seconds, releases the previous controller before replacement, and stops control when configuration is invalid or pairing is revoked. Missing login credentials leave the plugin active and waiting, so signing in again can restore the connection without restarting DSH. Both clients use DSH’s authorized Connection RPC to look up the current native chat. The Node plugin checks that the chat exists in its profile, then reads Core through the scoped Bridge pairing. A chat change clears the old default panel. Temporary lookup failures retain the verified panel for the current chat, while a confirmed unbind or authorization rejection clears it. Historical cards can still be opened manually. The RPC returns public panel configuration together with the binding status. The pairing credential stays in the Node plugin.

The DSH plugin reports local liveness, MCP readiness and loaded builds through the paired Bridge heartbeat. Core authorization follows the independent actions poll and can recover while the same DSH process stays running. Earlier installations continue to report runtime status through the actions poll.

`DSH_HOME` selects the installation root and `LAZYMIND_DSH_PROFILE` selects a profile (default `web`). Desktop-managed integrations ignore inherited endpoint and executable overrides. Deliberate deployment overrides belong in the connection record's `overrides` object, for example `LAZYMIND_WEB_URL`; invalid values report a configuration error. A standalone CLI without a connection record retains explicit environment overrides. Reconnecting preserves explicit record overrides and backs up the managed client configuration. A disconnected pairing is disabled while retained for explicit reconnection to existing runs.

Closing or minimizing the window does not stop a workflow. Old runs do not gain fabricated approval records. A historical log already corrupted by the old custom event must be backed up and repaired explicitly; replacing the plugin alone cannot run before DSH's cold-reader rejects that log.

## Recovering a log written by the old plugin

Installation never edits historical sessions. For the known non-ignorable `lazymind-workflow/open` failure, stop DSH and preview one affected log:

```sh
lazymind internal agent deepseek-harness repair-log --file /absolute/path/session.jsonl.zstd
```

Inspect the reported event sequences, then apply explicitly with `--apply --offline`. The command makes a byte-for-byte backup, changes only missing `ignorable` flags on the known event, and refuses a log changed during the operation. Keep DSH stopped throughout repair. Restore the reported backup to the original path, with DSH stopped, to undo. Other unknown events are not repaired by this command.

External steps publish each output with `workflow.artifact.publish` as soon as it
is available, using a stable positive sequence per output slot. After every
publication has been acknowledged, `workflow.step.complete` records the outcome
without resending artifacts. Publications update the run page but do not finish
the step or bypass review. Explicitly controlled sessions share the Core artifact writer and external
completion service, including steps delegated to the native executor. Ordinary
LazyMind sessions retain the upstream completion and editing behavior.
