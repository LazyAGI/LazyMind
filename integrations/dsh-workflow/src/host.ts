import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type { ToolDefinition, ToolExecution, ToolRunContext } from '@deepseek-ai/dsh-tools'
import type { HostTransport } from '../../workflow-agent-core/src/transport'
import type { ToolCall } from '../../workflow-agent-core/src/adapter'
import { createCoordinator } from '../../workflow-agent-core/src/coordinator'
import { createDispatcher } from '../../workflow-agent-core/src/dispatcher'
import { object } from '../../workflow-agent-core/src/protocol'
import { workflowOperation, workflowToolPrefix } from './events'
import { dshRuntime } from './host-adapter'
import { toolDefinitions, toolIssue, type ToolIssue } from './tool-registry'
import { workflowTool } from './tool'
import type { Pairing } from './bridge'
import { nativeConversationTool } from './conversation'

interface Registration {
  issue?: ToolIssue
  context?: Context
  ready: Promise<unknown>
  dispose?(): Promise<void>
  wrappers: Map<string, { original: ToolDefinition; dispose(): void }>
  resumeInbox?: boolean
}
export interface HostConfig { serverName: string; webUrl: string }

/** Wire DSH public hooks to the shared coordinator. MCP execution remains in workflowTool. */
export function installHost(ctx: Context, bridge: HostTransport, config: HostConfig, instanceId: string, pairing?: Pairing) {
  const lifetime = new AbortController()
  const runtime = dshRuntime(ctx, config.serverName, config.webUrl)
  const coordinator = createCoordinator(runtime, bridge, config.webUrl, lifetime.signal)
  const registrations = new Map<Agent, Registration>()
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

  function clear(entry: Registration) {
    for (const wrapper of entry.wrappers.values()) {
      try { wrapper.dispose() } catch { runtime.warn('LazyMind Workflow: tool cleanup failed') }
    }
    entry.wrappers.clear()
  }

  function failed(entry: Registration, error: unknown) {
    const issue = toolIssue(error)
    if (entry.issue !== issue) runtime.warn(`LazyMind Workflow: ${issue}`)
    entry.issue = issue
    clear(entry)
  }

  function wrap(agent: Agent, entry: Registration) {
    const context = entry.context
    if (!context) return
    try {
      const live = new Set<string>()
      let visible: Set<string> | undefined
      for (const original of toolDefinitions(ctx.tools)) {
        const { name } = original
        const operation = workflowOperation(name, config.serverName)
        if (operation === null && (!pairing || !name.startsWith(`mcp__${config.serverName}__`))) continue
        const previous = entry.wrappers.get(name)
        if (!previous) {
          // A local registration shadows inherited restrictions. Do not restore
          // a tool that this agent was never allowed to see.
          visible ??= new Set(toolDefinitions(ctx.tools, agent).map(tool => tool.name))
          if (!visible.has(name)) continue
        }
        live.add(name)
        if (previous?.original === original) continue
        entry.wrappers.delete(name)
        previous?.dispose()
        const definition = operation === null ? original : workflowTool(original, {
          hostSessionId: runtime.id(coordinator.driver(agent)), operation,
          afterResult: (value, exec) => own(coordinator.afterResult(value, call(exec))),
          shouldConclude: control => coordinator.shouldConclude(agent, control),
        })
        const dispose = context.tools.register(pairing ? nativeConversationTool(definition, pairing) : definition)
        entry.wrappers.set(name, { original, dispose })
      }
      for (const [name, wrapper] of entry.wrappers) {
        if (live.has(name)) continue
        entry.wrappers.delete(name)
        wrapper.dispose()
      }
      entry.issue = undefined
    } catch (error) { failed(entry, error) }
  }

  function attach(agent: Agent, entry: Registration) {
    // Inherit the real Agent context's scope tag, never a second copy of dsh-scope.
    try {
      const registration = agent.ctx.inject(['tools'], injected => {
        entry.context = injected
        injected.effect(() => () => {
          entry.context = undefined
          entry.wrappers.clear()
        })
        wrap(agent, entry)
      })
      entry.ready = registration.await().catch(async error => {
        failed(entry, error)
        await registration.dispose().catch(() => runtime.warn('LazyMind Workflow: tool subscription cleanup failed'))
        entry.dispose = undefined
      })
      entry.dispose = () => registration.dispose()
    } catch (error) { failed(entry, error) }
  }

  function ensure(agent: Agent): Registration {
    const existing = registrations.get(agent)
    if (existing) {
      if (!existing.dispose) attach(agent, existing)
      return existing
    }
    coordinator.ensure(agent)
    const entry: Registration = { ready: Promise.resolve(), wrappers: new Map() }
    registrations.set(agent, entry)
    attach(agent, entry)
    return entry
  }

  // The coordinator recognizes only a subset of the server's workflow tools.
  // Guard the whole namespace even if an earlier pre-execute listener allows the call.
  const workflowPrefix = workflowToolPrefix(config.serverName)
  const removeToolGuard = ctx.tools.guard(exec => {
    if (exec.agent && registrations.get(exec.agent)?.issue && exec.name.startsWith(workflowPrefix)) {
      return 'LazyMind workflow tools are unavailable. Retry after the connector recovers.'
    }
  })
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
      clear(entry)
      registrations.delete(agent)
      if (entry.dispose) void own(entry.dispose())
    }
    coordinator.forget(agent)
  })
  for (const agent of ctx.agents.list()) ensure(agent)

  const polling = createDispatcher(runtime, coordinator, bridge, instanceId, lifetime.signal).poll()
  const dispose = async () => {
    lifetime.abort()
    removeToolGuard()
    removeHook0(); removeHook1(); removeHook2(); removeHook3()
    await polling
    await Promise.allSettled([...tracked])
    for (const entry of registrations.values()) {
      clear(entry)
      await entry.dispose?.()
    }
    registrations.clear()
    coordinator.dispose()
  }
  // The registry may arrive after startup. Retry only failed scopes on the
  // next live MCP probe, including idle agents that receive no further turns.
  function refreshToolIssue(): ToolIssue | undefined {
    let issue: ToolIssue | undefined
    for (const [agent, entry] of registrations) {
      if (!entry.issue) continue
      if (!entry.dispose) attach(agent, entry)
      else wrap(agent, entry)
      issue ??= entry.issue
    }
    return issue
  }
  return { dispose, refreshToolIssue }
}
