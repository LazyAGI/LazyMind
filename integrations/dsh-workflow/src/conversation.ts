import { createHash, createHmac, timingSafeEqual } from 'node:crypto'
import type { Context } from '@deepseek-ai/cordis'
import type {} from '@deepseek-ai/dsh-workspace'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type { ToolDefinition } from '@deepseek-ai/dsh-tools'
import { waitUntil } from '../../workflow-agent-core/src/request-retry'
import type { Pairing } from './bridge'
import { object } from './protocol'

interface NativeTurn { turn_id: string; user: string; assistant: string; created_at: string }
interface NativeConversation {
  thread_id: string; cwd: string; display_name: string; native_updated_at: string; turns: NativeTurn[]
}

// Only visible text from human inputs and assistant messages belongs in conversation history.
export function visibleText(message: unknown): string {
  const content = object(message)?.content
  if (!Array.isArray(content)) return ''
  return content.flatMap(block => block?.type === 'text' && typeof block.text === 'string' ? [block.text] : []).join('\n').trim()
}

// The native ID survives a plugin restart. A hand-chosen prefix or a user
// prompt must never mark an unrelated native thread as a LazyMind execution.
function signedThread(digest: string, pairing: Pairing): string {
  const tag = createHmac('sha256', pairing.token).update(`dsh-chat:${pairing.connector_id}:${digest}`).digest('hex').slice(0, 32)
  return `session-lm-${digest}-${tag}`
}
export function managedThreadId(runId: string, pairing: Pairing): string {
  return signedThread(createHash('sha256').update(runId).digest('hex').slice(0, 32), pairing)
}
export function isManagedThread(id: string, pairing: Pairing): boolean {
  const match = /^session-lm-([0-9a-f]{32})-[0-9a-f]{32}$/.exec(id)
  return !!match && match[0] === id && timingSafeEqual(Buffer.from(id), Buffer.from(signedThread(match[1], pairing)))
}

export function nativeConversation(session: Agent['session']): NativeConversation | undefined {
  return projectConversation(session.header, session.ownEvents())
}

function projectConversation(
  header: Agent['session']['header'],
  events: ReturnType<Agent['session']['ownEvents']>,
  pairing?: Pairing,
): NativeConversation | undefined {
  if (header.origin === 'subagent' || header.delegationDepth) return
  const turns: NativeTurn[] = []
  let active: NativeTurn | undefined
  let title = ''
  let updated = header.createdAt
  for (const event of events) {
    const data = object(event.data)
    if (!data) continue
    if (event.type === 'session/title' && typeof data.title === 'string') title = data.title
    if (event.type === 'turn/start') active = undefined
    if (event.type === 'user/message') {
      const message = object(data.message) ?? data
      const user = visibleText(message)
      const source = object(message.source)
      if (source?.kind !== 'user' || !user) continue
      // The paired executor streams this turn to Core. Import only the native user's turns.
      if (pairing && typeof source.rpcId === 'string' && isManagedThread(source.rpcId, pairing)) {
        active = undefined
        continue
      }
      active = { turn_id: typeof message.id === 'string' ? message.id : 'user-' + event.seq,
        user, assistant: '', created_at: new Date(event.time).toISOString() }
      turns.push(active)
    } else if (event.type === 'assistant/message' && active) {
      const answer = visibleText(data.message)
      if (answer) active.assistant += (active.assistant ? '\n\n' : '') + answer
    }
    updated = event.time
  }
  if (!turns.length) return
  return { thread_id: header.id, cwd: header.cwd ?? '', display_name: title || turns[0].user,
    native_updated_at: new Date(updated).toISOString(), turns }
}

export async function visibleNativeSessions(ctx: Context, pairing: Pairing, signal: AbortSignal) {
  const { items } = await ctx.sessionController.list({}, signal)
  // DSH keeps archived transcripts in the session store and tracks visibility in the workspace registry.
  const archived = new Set(ctx.workspaceRegistry.archivedSessionIds)
  return items.filter(row => !row.blank && row.origin !== 'subagent' &&
    !archived.has(row.sessionId) && !isManagedThread(row.sessionId, pairing))
}

// Read the same visible catalog as DSH, including closed sessions, without starting their agents.
export async function pollNativeConversations(
  ctx: Context, pairing: Pairing,
  sync: (snapshot: NativeConversation, signal: AbortSignal) => Promise<void>,
  reconcile: (visible: string[] | null, signal: AbortSignal) => Promise<void>,
  accessRevision: (signal: AbortSignal) => Promise<string>,
  signal: AbortSignal,
): Promise<void> {
  let lastAccess: string | undefined
  let lastCatalog: string | undefined
  const synced = new Map<string, string>()
  async function syncCatalog() {
    const revision = await accessRevision(signal)
    if (signal.aborted) return
    if (revision !== lastAccess) {
      synced.clear()
      lastCatalog = undefined
      if (!revision) await reconcile(null, signal)
      lastAccess = revision
    }
    if (!revision) return
    const items = await visibleNativeSessions(ctx, pairing, signal)
    const visible = new Set<string>(items.map(row => row.sessionId))
    for (const id of synced.keys()) if (!visible.has(id)) synced.delete(id)
    const ids = [...visible].sort()
    const catalog = JSON.stringify(ids)
    if (!signal.aborted && catalog !== lastCatalog) {
      try {
        await reconcile(ids, signal)
        lastCatalog = catalog
      } catch {
        if (!signal.aborted) ctx.logger.warn('LazyMind conversation visibility sync failed')
      }
    }
    for (const row of items) {
      if (signal.aborted) return
      if (row.running) {
        synced.delete(row.sessionId)
        continue
      }
      const revision = row.updatedAt + '/' + (row.projections?.asOfSeq ?? '')
      if (synced.get(row.sessionId) === revision) continue
      try {
        const { session, events, inheritedEventCount } = await ctx.sessionQuery.readSession(row.sessionId)
        if (signal.aborted) return
        const snapshot = projectConversation(session, events.slice(inheritedEventCount), pairing)
        if (snapshot) await sync(snapshot, signal)
        synced.set(row.sessionId, revision)
      } catch {
        if (!signal.aborted) ctx.logger.warn('LazyMind conversation history sync failed')
      }
    }
  }
  while (!signal.aborted) {
    try {
      await syncCatalog()
    } catch {
      if (!signal.aborted) ctx.logger.warn('LazyMind conversation list unavailable')
    }
    await waitUntil(Date.now() + 15_000, signal).catch(() => {})
  }
}

export function nativeConversationTool(original: ToolDefinition, pairing: Pairing): ToolDefinition {
  return {
    ...original,
    async execute(args, exec) {
      if (!exec.agent) return original.execute(args, exec)
      const session = nativeConversation(exec.agent.session)
      if (!session) return original.execute(args, exec)
      const latest = session.turns[session.turns.length - 1]
      // The DSH MCP client forwards arguments but has no per-call metadata hook.
      // Attach the paired host's evidence after model argument validation. The local
      // proxy verifies and removes it before forwarding or recording any arguments.
      const body = JSON.stringify({ thread_id: session.thread_id, turn_id: latest.turn_id,
        message: latest.user.slice(0, 8192), cwd: session.cwd, issued_at: Date.now(), tool: original.name,
        ...(isManagedThread(session.thread_id, pairing) ? { managed: true } : {}) })
      const mac = createHmac('sha256', pairing.token).update(body).digest('hex')
      return original.execute({ ...object(args), __lazymind_dsh_source: { body, mac } }, exec)
    },
    output: { ...original.output, presentationMeta(args, value) {
      const meta = original.output.presentationMeta?.(args, value)
      return { ...object(meta), lazymind_conversation_connector: pairing.connector_id } as ReturnType<NonNullable<typeof original.output.presentationMeta>>
    } },
  }
}
