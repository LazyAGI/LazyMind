import type { Context } from '@deepseek-ai/cordis'
import { randomUUID } from 'node:crypto'
import { DshBridge, loadPairing, reportRuntime } from './bridge'
import { installHost } from './host'
import { pollNativeConversations } from './conversation'
import { dispatcherLock } from './runtime-lock'
import { installPresentationConfig, type PresentationConfig } from './presentation-config'
import { resolveConnection, watchConnection, type ConnectionConfig } from './connection'
import type { ToolIssue } from './tool-registry'
import { mcpReadiness } from './mcp-readiness'
import { observeChatReviews, pollChat } from './outbound-chat'
import { connectorBuild } from './connector-build'
import { installBindingRPC } from './binding-rpc'
import type { BindingResult, LookupBinding } from '../../workflow-agent-core/src/adapter'

export { connectorBuild }
const processStartedAt = Math.round(Date.now() - process.uptime() * 1000)
const processInstance = randomUUID()

export type Config = ConnectionConfig
export const inject = ['tools', 'agents', 'sessionController', 'sessionQuery', 'workspaceRegistry']

/** Pairing and live addresses are resolved together; inherited endpoint env is ignored. */
export async function apply(ctx: Context, config: Config): Promise<void> {
  let presentation: PresentationConfig | undefined
  let binding: { lookup: LookupBinding; config: PresentationConfig } | undefined
  let panel: { status: BindingResult['status'] | 'waiting-session'; at: number } | undefined
  let clientBuild: string | undefined
  let lastError = ""
  const readiness = new Map<string, ReturnType<typeof mcpReadiness>>()
  installPresentationConfig(ctx, () => presentation)
  installBindingRPC(ctx, () => binding, (status, build) => {
    if (status !== 'waiting-session') panel = { status, at: Date.now() }
    if (build) clientBuild = build
  })
  const stop = watchConnection(signal => resolveConnection(config, signal), async current => {
    const pairing = await loadPairing(current.pairingFile)
    const instance = randomUUID()
    const release = await dispatcherLock(current.pairingFile, instance, processInstance)
    try {
      let mcpReady = readiness.get(current.serverName)
      if (!mcpReady) { mcpReady = mcpReadiness(ctx, current.serverName); readiness.set(current.serverName, mcpReady) }
      const identity: Record<string, string> = current.configRevision && pairing.runtime_revision ? {
        'X-LazyMind-DSH-Dispatcher': instance,
        'X-LazyMind-DSH-Process': processInstance,
        'X-LazyMind-DSH-Config-Revision': current.configRevision,
        'X-LazyMind-DSH-Pairing-Revision': pairing.runtime_revision,
      } : {}
      const host = new DshBridge(current.bridgeUrl, pairing, async () => identity)
      const { dispose, refreshToolIssue } = installHost(ctx, host, current, instance, pairing)
      const runtimeHeaders = async (signal: AbortSignal) => {
        let issue: ToolIssue | undefined
        const ready = await mcpReady(signal, value => { issue = value })
        issue ??= refreshToolIssue()
        return {
          ...identity,
          'X-LazyMind-MCP-Ready': ready && !issue ? '1' : '0',
          ...(issue ? { 'X-LazyMind-DSH-Tool-Issue': issue } : {}),
          'X-LazyMind-DSH-Build': connectorBuild,
          'X-LazyMind-DSH-Process': processInstance,
          'X-LazyMind-DSH-Process-Started-At': String(processStartedAt),
          'X-LazyMind-DSH-Panel': panel && Date.now() - panel.at < 20_000 ? panel.status : 'waiting-session',
          ...(clientBuild ? { 'X-LazyMind-DSH-Client-Build': clientBuild } : {}),
        }
      }
      const stopReviewObserver = observeChatReviews(ctx, pairing, current.serverName)
      const runtimeLifetime = new AbortController()
      const heartbeat = current.configRevision && pairing.runtime_revision
        ? reportRuntime(host, runtimeHeaders, runtimeLifetime.signal)
        : Promise.resolve()
      const history = pollNativeConversations(ctx, pairing,
        (snapshot, signal) => host.syncConversation({ ...snapshot, can_resume: true }, signal),
        (visible, signal) => host.syncConversation(visible === null ? { session_access_enabled: false } : { visible_thread_ids: visible }, signal),
        signal => host.conversationAccessRevision(signal),
        runtimeLifetime.signal)
      const polling = pollChat(ctx, host, pairing, runtimeLifetime.signal)
      presentation = { serverName: current.serverName, webUrl: current.webUrl }
      binding = { lookup: host.lookupBinding('deepseek-harness'), config: presentation }
      lastError = ""
      return async () => {
        runtimeLifetime.abort()
        stopReviewObserver()
        try {
          const failure = (await Promise.allSettled([heartbeat, polling, history, dispose()])).find(result => result.status === 'rejected')
          if (failure) throw failure.reason
        } finally { await release() }
      }
    } catch (error) { await release(); throw error }
  }, error => {
    presentation = undefined
    binding = undefined
    panel = undefined
    clientBuild = undefined
    const message = error instanceof Error ? error.message : ''
    if (message && message !== lastError) console.warn('LazyMind Workflow:', message)
    if (message) lastError = message
  })
  ctx.effect(() => stop)
  // Login and the local runtime may recover after DSH has booted. Keep the
  // resolver alive rather than making an optional connection fatal to DSH.
  await stop.ready.catch(() => {})
}
