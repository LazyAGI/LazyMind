import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type { ToolDefinition, ToolExecution, ToolRunContext } from '@deepseek-ai/dsh-tools'
import type { HostTransport } from '../../workflow-agent-core/src/transport'
import type { ToolCall } from '../../workflow-agent-core/src/adapter'
import { createCoordinator } from '../../workflow-agent-core/src/coordinator'
import { createDispatcher } from '../../workflow-agent-core/src/dispatcher'
import { object } from '../../workflow-agent-core/src/protocol'
import { workflowOperation } from './events'
import { dshRuntime } from './host-adapter'
import { workflowTool } from './tool'
import type { Pairing } from './bridge'
import { nativeConversation, nativeConversationTool, hasNativeConversation, isManagedThread } from './conversation'

interface Registration {
  context?: Context
  ready: Promise<unknown>
  dispose(): Promise<void>
  wrappers: Map<string, { original: ToolDefinition; dispose(): void }>
  resumeInbox?: boolean
}
export interface HostConfig { serverName: string; webUrl: string }

/** Wire DSH public hooks to the shared coordinator. MCP execution remains in workflowTool. */
export function installHost(ctx: Context, bridge: HostTransport, config: HostConfig, instanceId: string, conversations?: { pairing: Pairing; sync(snapshot: NonNullable<ReturnType<typeof nativeConversation>>, signal: AbortSignal): Promise<void> }): () => Promise<void> {
  const lifetime = new AbortController()
  const runtime = dshRuntime(ctx, config.serverName, config.webUrl)
  const coordinator = createCoordinator(runtime, bridge, config.webUrl, lifetime.signal)
  const registrations = new Map<Agent, Registration>()
  const observed = new WeakSet<Agent>()
  const tracked = new Set<Promise<unknown>>()
  const own = <T>(promise: Promise<T>): Promise<T> => {
    tracked.add(promise)
    void promise.then(() => tracked.delete(promise), () => tracked.delete(promise))
    return promise
  }
  const call = (exec: Readonly<ToolExecution> | ToolRunContext): ToolCall<Agent> => ({
    agent: exec.agent, operation: workflowOperation(exec.name, config.serverName),
    arguments: 'arguments' in exec ? exec.arguments : undefined,
    signal: exec.signal,
    callId: exec.callId, nested: !!exec.parent,
  })

  function wrap(agent: Agent, registration: Registration) {
    const context = registration.context
    if (!context) return
    const live = new Set<string>()
    for (const schema of ctx.tools.schemas()) {
      const operation = workflowOperation(schema.name, config.serverName)
      if (operation === null && (!conversations || !schema.name.startsWith(`mcp__${config.serverName}__`))) continue
      live.add(schema.name)
      const original = ctx.tools.get(schema.name)
      const previous = registration.wrappers.get(schema.name)
      if (!original || previous?.original === original) continue
      previous?.dispose()
      const definition = operation === null ? original : workflowTool(original, {
        hostSessionId: runtime.id(coordinator.driver(agent)), operation,
        afterResult: (value, exec) => own(coordinator.afterResult(value, call(exec))),
        shouldConclude: control => coordinator.shouldConclude(agent, control),
      })
      registration.wrappers.set(schema.name, { original, dispose: context.tools.register(conversations ? nativeConversationTool(definition, conversations.pairing, observed) : definition) })
    }
    for (const [name, value] of registration.wrappers) if (!live.has(name)) { value.dispose(); registration.wrappers.delete(name) }
  }

  function ensure(agent: Agent): Registration {
    const existing = registrations.get(agent)
    if (existing) return existing
    coordinator.ensure(agent)
    const entry: Registration = { ready: Promise.resolve(), dispose: async () => {}, wrappers: new Map() }
    registrations.set(agent, entry)
    // Inherit the real Agent context's scope tag, never a second copy of dsh-scope.
    const registration = agent.ctx.inject(['tools'], injected => {
      entry.context = injected
      wrap(agent, entry)
    })
    entry.ready = registration.await()
    entry.dispose = () => registration.dispose()
    return entry
  }

  const removeHook0 = ctx.on('agent/pre-step', (payload, next) => own((async () => {
    const registration = ensure(payload.agent)
    const decision = coordinator.beforeTurn({ ...payload, messages: payload.messages.map(message => {
      const source = object(object(message)?.source)
      return { user: source?.kind === 'user', requestId: typeof source?.rpcId === 'string' ? source.rpcId : undefined }
    }) })
    const [allowed] = await Promise.all([decision, registration.ready])
    wrap(payload.agent, registration)
    if (allowed === 'skip') {
      registration.resumeInbox = true
      return { kind: 'enter' as const, messages: [] }
    }
    return allowed ? next() : { kind: 'reject' as const }
  })()))
  const removeHook1 = ctx.on('tools/ptc-dispatch-log', async (dispatch, next) => {
    const content = await next()
    const run = coordinator.takeNestedLink(dispatch.subCallId)
    if (!run) return content
    const { url: _url, ...identity } = run
    return [...content, { type: 'text', text: JSON.stringify({ lazymind_workflow: identity }) }]
  })
  const removeHook2 = ctx.on('agent/status', ({ agent, status }) => {
    if (status !== 'idle') return
    coordinator.idle(agent)
    if (conversations && !isManagedThread(agent.session.id, conversations.pairing) &&
      (observed.has(agent) || hasNativeConversation(agent, conversations.pairing.connector_id))) {
      const snapshot = nativeConversation(agent.session)
      if (snapshot) void own(conversations.sync(snapshot, lifetime.signal).catch(() => {
        if (!lifetime.signal.aborted) ctx.logger.warn('LazyMind conversation history sync failed')
      }))
    }
    const registration = registrations.get(agent)
    if (!registration?.resumeInbox) return
    registration.resumeInbox = false
    // DSH ends its driver after an empty first step. Wake the existing inbox
    // by moving its last item in place, preserving IDs and FIFO order.
    const pending = agent.inbox.nextTurn.at(-1)
    if (pending && agent.inbox.remove(pending.id)) agent.followup(pending)
  })
  const removeHook3 = ctx.on('agent/disposed', ({ agent }) => {
    const entry = registrations.get(agent)
    if (entry) {
      for (const wrapper of entry.wrappers.values()) wrapper.dispose()
      registrations.delete(agent)
      void own(entry.dispose())
    }
    coordinator.forget(agent)
  })
  for (const agent of ctx.agents.list()) ensure(agent)

  const polling = createDispatcher(runtime, coordinator, bridge, instanceId, lifetime.signal).poll()
  return async () => {
    lifetime.abort()
    removeHook0(); removeHook1(); removeHook2(); removeHook3()
    await polling
    await Promise.allSettled([...tracked])
    for (const entry of registrations.values()) {
      for (const wrapper of entry.wrappers.values()) wrapper.dispose()
      await entry.dispose()
    }
    registrations.clear()
    coordinator.dispose()
  }
}
