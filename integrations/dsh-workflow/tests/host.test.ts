import { createHash } from 'node:crypto'
import { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import { createScope, scopeTarget } from '@deepseek-ai/dsh-scope'
import { Session, type SessionId, type UserMessage } from '@deepseek-ai/dsh-session'
import SystemPrompt from '@deepseek-ai/dsh-system-prompt'
import ToolRuntime, { type ToolDefinition, type ToolExecutionInput } from '@deepseek-ai/dsh-tools'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { BridgeError, type HostTransport } from '../src/bridge'
import { installHost } from '../src/host'
import type { WorkflowControl } from '../src/protocol'

// Match the released MCP client's publicToolName contract, including identity suffixes.
const publicName = (name: string) => name.startsWith('mcp__lazymind__workflow_')
  ? `${name}_${createHash('sha256').update(`lazymind\0${name.slice('mcp__lazymind__'.length).replaceAll('_', '.')}`).digest('hex').slice(0, 12)}` : name

const cleanup: Array<() => Promise<unknown>> = []
afterEach(async () => { for (const dispose of cleanup.splice(0).reverse()) await dispose() })

async function fixture({ conflict = false, earlyAllow = false, history, native = false, ownership = 'legacy' }: {
  conflict?: boolean; earlyAllow?: boolean; history?: 'start' | 'completion'; native?: boolean; ownership?: 'legacy' | 'subagents' | 'none'
} = {}) {
  const ctx = new Context()
  const prompt = ctx.plugin(SystemPrompt)
  await prompt.await(); cleanup.push(() => prompt.dispose())
  const tools = ctx.plugin(ToolRuntime)
  await tools.await(); cleanup.push(() => tools.dispose())
  let toolsContext = ctx
  const access = ctx.inject(['tools'], injected => { toolsContext = injected })
  await access.await(); cleanup.push(() => access.dispose())
  const agents: Agent[] = []
  const parents = new Map<Agent, Agent>()
  // Fake lifecycle handles at the host boundary; scope routing and tool execution use the released SDK.
  const makeAgent = (id: string, parent?: Agent, delegated = false) => {
    const session = Session.create(id as SessionId)
    const handle = { session: delegated ? Session.create(session.id, [], { ...session.header, origin: 'subagent' }) : session, status: 'running', ctx }
    const agent = handle as unknown as Agent
    const scope = createScope(toolsContext, agent, ownership === 'legacy' && parent ? { parent } : undefined)
    handle.ctx = scope.ctx
    agents.push(agent)
    if (parent) parents.set(agent, parent)
    cleanup.push(() => scope.dispose())
    return agent
  }
  const root = makeAgent('native-root')
  const child = makeAgent('native-child', root)
  const unrelated = makeAgent('native-unrelated')
  ctx.provide('agents', { list: () => agents, get: (id: string) => agents.find(a => a.session.id === id),
    ...(ownership === 'legacy' ? { isOwnedBy: (id: string, parent: Agent) => parents.get(agents.find(a => a.session.id === id)!) === parent } : {}) })
  const rootOf = vi.fn((agent: Agent): Agent => {
    let parent: Agent | undefined
    while ((parent = parents.get(agent))) agent = parent
    return agent
  })
  if (ownership === 'subagents') ctx.provide('subagents', { rootOf })
  let control: WorkflowControl = { protocol: 'workflow.control.v1', session_id: 'run-1', state_version: 1,
    continuation: 'continue', admission: { can_begin: true }, active_execution_ids: [], active_executions: 0,
    binding: { driver_session_id: 'native-root', bound: true } }
  const bridge: HostTransport = {
    bind: vi.fn(async () => control), state: vi.fn(async () => control),
    actions: vi.fn(async () => ({ actions: [] })),
    action: vi.fn(async () => { throw new BridgeError('WORKFLOW_NOT_FOUND', 'not a host action', 404) }),
    claim: vi.fn(), settle: vi.fn(),
  }
  const definition = (name: string, execute: ToolDefinition['execute']): ToolDefinition => ({
    name: publicName(name), description: name, parameters: { type: 'object', properties: {} },
    output: { schema: { type: 'object' }, render: () => [{ type: 'text', text: 'ok' }] }, execute,
  })
  ctx.tools.register(definition('mcp__lazymind__workflow_state', async () => ({ structuredContent: {
    session_id: 'unrelated-run', interaction_url: 'http://localhost:8090/workflow-runs/unrelated-run',
  } })))
  ctx.tools.register(definition('mcp__lazymind__workflow_start', async () => ({ structuredContent: {
    session_id: 'run-1', state: { control },
  } })))
  const begin = vi.fn<ToolDefinition['execute']>(async () => {
    control = { ...control, state_version: 2, active_execution_ids: ['attempt-1'], active_executions: 1, ...(native ? { native_execution_ids: ['attempt-1'], continuation: 'awaiting_executor', admission: { can_begin: false } } : {}) }
    return { structuredContent: { execution: { execution_id: 'attempt-1', executor_host: native ? 'lazymind' : 'external-agent' }, state: { control } } }
  })
  ctx.tools.register(definition('mcp__lazymind__workflow_step_begin', begin))
  const publish = vi.fn<ToolDefinition['execute']>(async () => ({ structuredContent: { saved: true } }))
  ctx.tools.register(definition('mcp__lazymind__workflow_artifact_publish', publish))
  ctx.tools.register(definition('mcp__lazymind__workflow_step_complete', async () => {
    control = { ...control, state_version: 3, active_execution_ids: [], active_executions: 0,
      continuation: 'awaiting_user', admission: { can_begin: false, reason: 'review_pending' } }
    return { structuredContent: { execution_id: 'attempt-1', control } }
  }))
  const shell = vi.fn(async () => ({ done: true }))
  ctx.tools.register(definition('shell', shell))
  child.ctx.tools.register(definition('structured_output', async (_args, exec) => { exec.concludeTurn(); return { recorded: true } }))
  if (history === 'completion') {
    control = { ...control, continuation: 'awaiting_user', state_version: 3, admission: { can_begin: false } }
    root.session.append('tool/ptc-dispatch', {
      rootCallId: 'code' as ToolExecutionInput['callId'], parentCallId: 'code' as ToolExecutionInput['callId'],
      subCallId: 'code:1' as ToolExecutionInput['callId'], name: publicName('mcp__lazymind__workflow_step_complete'),
      arguments: {}, isError: false, content: [{type: 'text', text: JSON.stringify({lazymind_workflow: {
        runId: 'run-1', hostSessionId: 'native-root',
        operation: 'step_complete', executionId: 'attempt-1',
      }})}],
    })
  }
  if (history === 'start') root.session.append('tool/ptc-dispatch', {
    rootCallId: 'start' as ToolExecutionInput['callId'], parentCallId: 'start' as ToolExecutionInput['callId'],
    subCallId: 'start:1' as ToolExecutionInput['callId'], name: publicName('mcp__lazymind__workflow_start'),
    arguments: {}, isError: false, content: [{ type: 'text', text: JSON.stringify({ lazymind_workflow: {
      runId: 'run-1', hostSessionId: root.session.id, operation: 'start',
    } }) }],
  })
  const releaseConflict = conflict
    ? root.ctx.tools.register(definition('mcp__lazymind__workflow_start', async () => ({}))) : undefined
  if (earlyAllow) ctx.on('tools/pre-execute', async () => ({ kind: 'allow' as const }))
  let toolIssue!: () => string | undefined
  const installed = ctx.inject(['tools', 'agents'], injected => {
    const { dispose, refreshToolIssue } = installHost(injected, bridge, { serverName: 'lazymind', webUrl: 'http://localhost:8090' }, 'instance-1')
    toolIssue = refreshToolIssue
    injected.effect(() => dispose)
  })
  await installed.await()
  cleanup.push(() => installed.dispose())
  let call = 0
  const execute = (name: string, agent = root, args: unknown = {}) => ctx.tools.execute({
    callId: `call-${++call}` as ToolExecutionInput['callId'], name: publicName(name), agent, arguments: args, signal: new AbortController().signal,
  })
  const turn = (agent = root, messages: UserMessage[] = []) => ctx.waterfall(scopeTarget(agent, agent), 'agent/pre-step', {
    agent, turn: 2, step: 0, messages, signal: new AbortController().signal,
  }, async () => ({ kind: 'enter' as const, messages }))
  return { turn, toolIssue, releaseConflict, ctx, root, child, unrelated, bridge, shell, definition, execute, begin, publish, rootOf, makeAgent, agents }
}

it.each(['subagents', 'none'] as const)('allows ordinary conversation without isOwnedBy (%s)', async ownership => {
  const f = await fixture({ ownership })
  expect((await f.turn()).kind).toBe('enter')
  expect(f.bridge.state).not.toHaveBeenCalled()
})

describe.each(['legacy', 'subagents'] as const)('workflow host isolation through DSH public scopes (%s)', ownership => {
  it('concludes human submission and gates the next automatic step without guarding tools', async () => {
    const f = await fixture({ ownership })
    await f.execute('mcp__lazymind__workflow_start')
    await f.execute('mcp__lazymind__workflow_step_begin', f.root, { session_id: 'run-1' })
    const result = await f.execute('mcp__lazymind__workflow_step_complete', f.root, { session_id: 'run-1', execution_id: 'attempt-1' })
    expect(result).toMatchObject({ isError: false, concludesTurn: true })
    expect((await f.turn()).kind).toBe('reject')
    expect((await f.turn(f.unrelated)).kind).toBe('enter')
    // Direct tool calls reach their implementation; Core owns Workflow request validation.
    expect((await f.execute('shell')).isError).toBe(false)
    expect((await f.execute('shell', f.unrelated)).isError).toBe(false)
    expect(f.shell).toHaveBeenCalledTimes(2)
  })

  it('lets a child report its required structured output while its parent remains paused', async () => {
    const f = await fixture({ ownership })
    await f.execute('mcp__lazymind__workflow_start')
    await f.execute('mcp__lazymind__workflow_step_begin', f.child, { session_id: 'run-1' })
    const submitted = await f.execute('mcp__lazymind__workflow_step_complete', f.child, { session_id: 'run-1', execution_id: 'attempt-1' })
    expect(submitted.isError).toBe(false)
    expect(submitted).not.toHaveProperty('concludesTurn')
    expect((await f.turn()).kind).toBe('reject')
    vi.mocked(f.bridge.state).mockClear().mockRejectedValue(new Error('bridge offline'))
    expect((await f.turn(f.child)).kind).toBe('enter')
    expect(f.bridge.state).not.toHaveBeenCalled()
    expect(await f.execute('structured_output', f.child)).toMatchObject({ isError: false, concludesTurn: true })
  })

  it('allows user conversation and forwards Core rejection without a host tool gate', async () => {
    const f = await fixture({ ownership })
    await f.execute('mcp__lazymind__workflow_start')
    await f.execute('mcp__lazymind__workflow_step_begin', f.root, { session_id: 'run-1' })
    await f.execute('mcp__lazymind__workflow_step_complete', f.root, { session_id: 'run-1', execution_id: 'attempt-1' })
    const messages = [{ source: { kind: 'user', rpcId: 'manual-1' }, content: [{ type: 'text', text: 'Check something else' }] }] as unknown as UserMessage[]
    const decision = await f.turn(f.root, messages)
    expect(decision.kind).toBe('enter')
    expect((await f.execute('shell', f.root)).isError).toBe(false)
    vi.mocked(f.bridge.state).mockClear()
    f.begin.mockRejectedValueOnce(new Error('WORKFLOW_ADMISSION_DENIED: review pending'))
    const args = { session_id: 'run-1', step_id: 'next' }
    const rejected = await f.execute('mcp__lazymind__workflow_step_begin', f.root, args)
    expect(f.begin).toHaveBeenLastCalledWith(args, expect.anything())
    expect(rejected.isError).toBe(true)
    expect(JSON.stringify(rejected.content)).toContain('WORKFLOW_ADMISSION_DENIED: review pending')
    expect(f.bridge.state).not.toHaveBeenCalled()
  })
})

it('preserves a subagent runtime ownership rejection instead of treating the child as an independent driver', async () => {
  const f = await fixture({ ownership: 'subagents' })
  f.rootOf.mockImplementation(agent => {
    if (agent === f.child) throw new Error('agent has no active runtime owner')
    return agent
  })
  expect((await f.turn(f.child)).kind).toBe('reject')
  expect(f.bridge.bind).not.toHaveBeenCalled()
})

it('keeps a resumed child bound to its live root after its intermediate creator leaves', async () => {
  const f = await fixture({ ownership: 'subagents' })
  const descendant = f.makeAgent('resumed-descendant', f.child, true)
  f.agents.splice(f.agents.indexOf(f.child), 1)
  expect((await f.turn(descendant)).kind).toBe('enter')
  expect((await f.execute('mcp__lazymind__workflow_start', descendant)).isError).toBe(false)
  expect(f.bridge.bind).toHaveBeenCalledWith('run-1', f.root.session.id, expect.any(AbortSignal))
})

it('refuses to assign a delegated session an independent binding when the subagent runtime is unavailable', async () => {
  const f = await fixture({ ownership: 'none' })
  const orphan = f.makeAgent('orphaned-child', f.root, true)
  await expect(f.turn(orphan)).rejects.toThrow('DSH subagent runtime ownership is unavailable')
  expect(f.bridge.bind).not.toHaveBeenCalled()
})

it('restores a review barrier from a standard PTC event before an automatic step after restart', async () => {
  const f = await fixture({ history: 'completion' })
  expect((await f.turn()).kind).toBe('reject')
})

it('concludes a created workflow when synchronous binding is unavailable', async () => {
  const f = await fixture()
  vi.mocked(f.bridge.bind).mockRejectedValueOnce(new Error('bridge offline'))
  vi.mocked(f.bridge.state).mockResolvedValue({protocol: 'workflow.control.v1', session_id: 'run-1', state_version: 1, continuation: 'binding_required', admission: {can_begin: false}, binding: {bound: false}})
  const result = await f.execute('mcp__lazymind__workflow_start')
  expect(result).toMatchObject({isError: false, concludesTurn: true})
  expect((await f.turn()).kind).toBe('reject')
})

it('yields automatic execution while Core runs a native step', async () => {
  const f = await fixture({ native: true })
  await f.execute('mcp__lazymind__workflow_start')
  expect(await f.execute('mcp__lazymind__workflow_step_begin', f.root, { session_id: 'run-1' })).toMatchObject({ isError: false, concludesTurn: true })
  expect((await f.turn()).kind).toBe('reject')
  expect(f.shell).not.toHaveBeenCalled()
  expect((await f.execute('shell', f.unrelated)).isError).toBe(false)
})

it('consumes an already completed model notification without blocking the next queued model', async () => {
  const f = await fixture({ native: true })
  await f.execute('mcp__lazymind__workflow_start')
  await f.execute('mcp__lazymind__workflow_step_begin')
  const control = { ...await f.bridge.state('run-1', new AbortController().signal),
    binding: { bound: true, driver_session_id: f.root.session.id, connector_id: 'connector' } }
  vi.mocked(f.bridge.state).mockResolvedValue(control)
  const action = { id: 'finished-model', session_id: 'run-1', native_session_id: f.root.session.id,
    connector_id: 'connector', kind: 'model_generate' as const, execution_id: 'model-1', status: 'accepted' }
  vi.mocked(f.bridge.action).mockResolvedValue({ action: { ...action, consumed_at: 'now' }, control })
  const messages = [{ source: { kind: 'user', rpcId: action.id }, content: [] }] as unknown as UserMessage[]
  expect(await f.turn(f.root, messages)).toEqual({ kind: 'enter', messages: [] })
  const pending = [{ id: 'first' }, { id: 'last' }] as UserMessage[]
  const followup = vi.fn((message: UserMessage) => { pending.push(message) })
  Object.assign(f.root, { inbox: { nextTurn: pending, remove: (id: string) => {
    const index = pending.findIndex(message => message.id === id)
    if (index < 0) return false
    pending.splice(index, 1)
    return true
  } }, followup })
  f.ctx.emit(scopeTarget(f.root, f.root), 'agent/status', { agent: f.root, status: 'idle' })
  expect(pending.map(message => message.id)).toEqual(['first', 'last'])
  expect(followup).toHaveBeenCalledOnce()
  vi.mocked(f.bridge.action).mockResolvedValue({ action: { ...action, id: 'next-model', execution_id: 'model-2' }, control })
  const next = [{ source: { kind: 'user', rpcId: 'next-model' }, content: [] }] as unknown as UserMessage[]
  expect(await f.turn(f.root, next)).toEqual({ kind: 'enter', messages: next })
  expect(f.shell).not.toHaveBeenCalled()
})

it('does not bind historical discovery reads to the current driver', async () => {
  const f = await fixture()
  vi.mocked(f.bridge.state).mockRejectedValue(new Error('legacy run has no control binding'))
  expect((await f.execute('mcp__lazymind__workflow_state', f.root, { session_id: 'unrelated-run' })).isError).toBe(false)
  expect(f.bridge.state).not.toHaveBeenCalled()
  expect((await f.execute('mcp__lazymind__workflow_start')).isError).toBe(false)
})

it('delivers a queued wake through the DSH session API without cancelling the current turn', async () => {
  const f = await fixture()
  await f.execute('mcp__lazymind__workflow_start')
  const control = await f.bridge.state('run-1', new AbortController().signal)
  const cancel = vi.fn()
  const prompt = vi.fn(async (_input: { content: Array<{text: string}> }) => ({}))
  f.ctx.provide('sessionController', { resolveAgent: async () => ({ agent: f.root }), cancel, prompt })
  const action = { id: 'panel-continue', session_id: 'run-1', kind: 'continue' as const,
    native_session_id: f.root.session.id, status: 'pending' }
  const claim = { action: { ...action, status: 'dispatching' }, dispatch_token: 'dispatch', control }
  vi.mocked(f.bridge.claim).mockResolvedValue(claim)
  vi.mocked(f.bridge.settle).mockResolvedValue(undefined)
  vi.mocked(f.bridge.actions).mockResolvedValueOnce({ actions: [action] })
  await vi.waitFor(() => expect(prompt).toHaveBeenCalledOnce(), { timeout: 2500 })
  expect(prompt).toHaveBeenCalledWith(expect.objectContaining({ sessionId: f.root.session.id, requestId: action.id, mode: 'queue' }), expect.any(AbortSignal))
  expect(f.bridge.action).not.toHaveBeenCalled()
  expect(cancel).not.toHaveBeenCalled()
})

it.each([false, true])('checks the open DSH session turn at native Stop (replaced=%s)', async replaced => {
  const f = await fixture()
  f.root.session.append('turn/start', { turn: 2 })
  await f.turn()
  await f.execute('mcp__lazymind__workflow_start')
  if (replaced) {
    f.root.session.append('turn/end', { turn: 2, reason: { kind: 'completed' } })
    f.root.session.append('turn/start', { turn: 3 })
  }
  const before = await f.bridge.state('run-1', new AbortController().signal)
  const control: WorkflowControl = { ...before, state_version: before.state_version + 1, continuation: 'stopped' }
  const cancel = vi.fn()
  f.ctx.provide('sessionController', { resolveAgent: async () => ({ agent: f.root }), cancel })
  const action = { id: 'panel-stop', session_id: 'run-1', kind: 'cancel' as const,
    native_session_id: f.root.session.id, status: 'pending' }
  const claim = { action: { ...action, status: 'dispatching' }, dispatch_token: 'dispatch', control }
  vi.mocked(f.bridge.claim).mockResolvedValue(claim)
  vi.mocked(f.bridge.action).mockResolvedValue(claim)
  vi.mocked(f.bridge.settle).mockResolvedValue(undefined)
  vi.mocked(f.bridge.actions).mockResolvedValueOnce({ actions: [action] })
  await vi.waitFor(() => expect(f.bridge.settle).toHaveBeenCalledOnce(), { timeout: 2500 })
  if (replaced) expect(cancel).not.toHaveBeenCalled()
  else {
    expect(cancel).toHaveBeenCalledOnce()
    expect(cancel).toHaveBeenCalledWith({ sessionId: f.root.session.id })
  }
})

it('preserves publication success and Core rejection without concluding the turn', async () => {
  const f = await fixture()
  await f.execute('mcp__lazymind__workflow_start')
  await f.execute('mcp__lazymind__workflow_step_begin', f.root, { session_id: 'run-1' })
  const args = { session_id: 'run-1', execution_id: 'attempt-1', output: { slot: 'pages', seq: 1, value: 'page' } }
  const published = await f.execute('mcp__lazymind__workflow_artifact_publish', f.root, args)
  expect(published.isError).toBe(false)
  expect(published.concludesTurn).not.toBe(true)
  f.publish.mockRejectedValueOnce(new Error('INVALID_EXECUTION_HANDLE'))
  const invalid = { ...args, execution_id: 'other' }
  const rejected = await f.execute('mcp__lazymind__workflow_artifact_publish', f.root, invalid)
  expect(f.publish).toHaveBeenLastCalledWith(invalid, expect.anything())
  expect(rejected.isError).toBe(true)
  expect(JSON.stringify(rejected.content)).toContain('INVALID_EXECUTION_HANDLE')
  expect(rejected.concludesTurn).not.toBe(true)
})

it('repairs an unbound run after restart only when the driver owns its persisted start receipt', async () => {
  const f = await fixture({ history: 'start' })
  vi.mocked(f.bridge.state).mockResolvedValue({ protocol: 'workflow.control.v1', session_id: 'run-1', state_version: 1,
    continuation: 'binding_required', admission: { can_begin: false }, binding: { bound: false } })
  const decision = await f.turn()
  expect(f.bridge.bind).toHaveBeenCalledWith('run-1', f.root.session.id, expect.any(AbortSignal))
  expect(decision.kind).toBe('enter')
})

it('does not repair binding based only on a completion receipt', async () => {
  const f = await fixture({ history: 'completion' })
  vi.mocked(f.bridge.state).mockResolvedValue({ protocol: 'workflow.control.v1', session_id: 'run-1', state_version: 1,
    continuation: 'binding_required', admission: { can_begin: false }, binding: { bound: false } })
  await f.turn()
  expect(f.bridge.bind).not.toHaveBeenCalled()
})

it('reads DSH tool metadata for the bound run through the export cutoff', async () => {
  const { dshRuntime } = await import('../src/host-adapter')
  const ctx = new Context()
  const time = Date.parse('2026-11-26T00:00:00Z')
  const events = [
    { type: 'tool/result', seq: 1, time, data: { meta: { lazymind_workflow: { runId: 'run-1', operation: 'start' } } } },
    { type: 'tool/call', seq: 2, time: time + 10, data: { callId: 'call-1', name: 'search', arguments: 'PRIVATE_ARGUMENT' } },
    { type: 'tool/result', seq: 3, time: time + 25, data: { error: { reason: 'PRIVATE_ERROR' }, message: { toolCallId: 'call-1' } } },
    { type: 'tool/call', seq: 4, time: time + 45, data: { callId: 'terminal', name: 'complete' } },
    { type: 'tool/call', seq: 5, time: time + 46, data: { callId: 'outstanding', name: 'outstanding' } },
    { type: 'tool/call', seq: 6, time: time + 51, data: { callId: 'late', name: 'late-tool' } },
    { type: 'tool/result', seq: 7, time: time + 52, data: { message: { toolCallId: 'terminal' } } },
    { type: 'tool/result', seq: 8, time: time + 53, data: { name: 'late-tool', message: { toolCallId: 'late' } } },
    { type: 'tool/result', seq: 9, time: time + 101, data: { message: { toolCallId: 'outstanding' } } },
  ]
  ctx.provide('sessionController', {
    async *follow() {
      yield { type: 'snapshot', header: { id: 'native-root' }, hasMore: false,
        records: events.map(event => ({ type: 'event', event })) }
    },
  })
  const runtime = dshRuntime(ctx, 'lazymind', 'http://localhost:8090')
  const rows = await runtime.readLogs?.(
    { id: 'read', run_id: 'run-1', driver_session_id: 'native-root', started_ms: time, cutoff_ms: time + 50, results_cutoff_ms: time + 100 },
    new AbortController().signal,
  )
  expect(rows).toContainEqual({
    time: new Date(time + 25).toISOString(), event: 'tool.result', tool: 'search', status: 'failed', duration_ms: 15,
  })
  expect(rows).toContainEqual({ time: new Date(time + 52).toISOString(), event: 'tool.result', tool: 'complete', status: 'completed', duration_ms: 7 })
  expect(rows?.filter(row => row.tool === 'outstanding').map(row => row.event)).toEqual(['tool.call'])
  expect(JSON.stringify(rows)).not.toMatch(/PRIVATE_|late-tool/)
})

it.each(['native', 'ptc'])('binds the driver through the %s registry without schemas()', async mode => {
  // Keep Cordis scopes and dispatch real. Expose just the 0.3 enumeration surface.
  const prototype = ToolRuntime.prototype
  const schemas = prototype.schemas
  const definitions = function(this: ToolRuntime, agent?: Agent) {
    return schemas.call(this, agent).map(({ name }) => this.get(name, agent)!)
  }
  const legacy = vi.spyOn(prototype, 'schemas').mockImplementation(() => { throw new Error('removed API') })
  Object.assign(prototype, {
    getAll: mode === 'native' ? definitions : () => [{ name: 'run_code' }],
    selectRoot(this: ToolRuntime) { return { bindings: definitions.bind(this) } },
  })
  try {
    const f = await fixture()
    expect((await f.turn()).kind).toBe('enter')
    expect(f.toolIssue()).toBeUndefined()
    expect((await f.execute('mcp__lazymind__workflow_start')).isError).toBe(false)
    expect(f.bridge.bind).toHaveBeenCalledWith('run-1', f.root.session.id, expect.any(AbortSignal))
    expect(legacy).not.toHaveBeenCalled()
  } finally {
    legacy.mockRestore()
    Reflect.deleteProperty(prototype, 'getAll')
    Reflect.deleteProperty(prototype, 'selectRoot')
  }
})

it.each([false, true])('isolates a scoped registration conflict and recovers (early allow: %s)', async earlyAllow => {
  const f = await fixture({ conflict: true, earlyAllow })
  expect((await f.turn()).kind).toBe('enter')
  expect(f.toolIssue()).toBe('dsh_tool_registration_failed')
  expect((await f.execute('shell')).isError).toBe(false)
  // Only start collides. Without the guard, step_begin reaches the raw MCP implementation.
  expect((await f.execute('mcp__lazymind__workflow_step_begin')).isError).toBe(true)
  expect(f.begin).not.toHaveBeenCalled()
  expect((await f.execute('mcp__lazymind__workflow_start')).isError).toBe(true)
  expect(f.bridge.bind).not.toHaveBeenCalled()
  expect((await f.execute('mcp__lazymind__workflow_start', f.unrelated)).isError).toBe(false)
  f.releaseConflict!()
  // A heartbeat can recover the registration before the agent gets a new turn.
  expect(f.toolIssue()).toBeUndefined()
  expect((await f.turn()).kind).toBe('enter')
  expect((await f.execute('mcp__lazymind__workflow_start')).isError).toBe(false)
  expect(f.bridge.bind).toHaveBeenCalledWith('run-1', f.root.session.id, expect.any(AbortSignal))
})

it.each([
  'draft_create', 'draft_get', 'draft_update', 'draft_diagnose', 'draft_start',
  'worker_grant', 'action_get', 'action_respond', 'action_cancel',
  'edit_context', 'edit_commit', 'artifact_preview',
])('blocks workflow_%s in a failed scope until registration recovers', async operation => {
  const f = await fixture({ conflict: true, earlyAllow: true })
  const name = `mcp__lazymind__workflow_${operation}`
  const raw = vi.fn(async () => ({ done: true }))
  f.ctx.tools.register(f.definition(name, raw))
  expect((await f.turn()).kind).toBe('enter')
  expect(f.toolIssue()).toBe('dsh_tool_registration_failed')
  expect((await f.execute(name)).isError).toBe(true)
  expect(raw).not.toHaveBeenCalled()

  expect((await f.execute(name, f.unrelated)).isError).toBe(false)
  f.releaseConflict!()
  expect(f.toolIssue()).toBeUndefined()
  expect((await f.execute(name)).isError).toBe(false)
  expect(raw).toHaveBeenCalledTimes(2)
})

it('isolates new workflow tools without blocking other servers or non-workflow tools', async () => {
  const f = await fixture({ conflict: true })
  const future = 'mcp__lazymind__workflow_future'
  const otherServer = 'mcp__other__workflow_draft_start'
  const search = 'mcp__lazymind__search'
  for (const name of [future, otherServer, search]) {
    f.ctx.tools.register(f.definition(name, async () => ({ done: true })))
  }
  expect(f.toolIssue()).toBe('dsh_tool_registration_failed')
  expect((await f.execute(future)).isError).toBe(true)
  expect((await f.execute(otherServer)).isError).toBe(false)
  expect((await f.execute(search)).isError).toBe(false)
})

it('keeps the review barrier and allows unrelated chat when the registry fails mid-session', async () => {
  const f = await fixture({ history: 'completion' })
  const failure = vi.spyOn(ToolRuntime.prototype, 'schemas').mockImplementation(() => { throw new Error('offline') })
  try {
    expect((await f.turn(f.unrelated)).kind).toBe('enter')
    expect((await f.turn()).kind).toBe('reject')
    expect(f.toolIssue()).toBeTruthy()
  } finally { failure.mockRestore() }
  expect((await f.turn()).kind).toBe('reject')
  expect((await f.turn(f.unrelated)).kind).toBe('enter')
  expect(f.toolIssue()).toBeUndefined()
})

it('does not expose restricted workflow tools by wrapping them in the child scope', async () => {
  const f = await fixture()
  const child = f.makeAgent('restricted', f.root)
  const name = publicName('mcp__lazymind__workflow_start')
  child.ctx.tools.restrict({ deny: [name] })
  expect((await f.turn(child)).kind).toBe('enter')
  expect(f.ctx.tools.get(name, child)).toBeUndefined()
  expect(f.toolIssue()).toBeUndefined()
})
