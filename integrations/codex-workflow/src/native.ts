import { hostLogEntry, type HostLogEntry, type HostLogRead } from '../../workflow-agent-core/src/log-record'
import { codexTargets, windowCdp } from './windows'
import { workflowTurnEvidence } from './ownership'
import { sessionExpression } from './presentation'
export { selectCodexTarget } from './windows'
export interface NativeTurn { id: string; status: string; startedAt?: number; items: any[] }
export interface NativeThread { id: string; turns: NativeTurn[]; active: boolean; owner?: boolean; ready?: boolean; ownerScope?: 'host' | 'window' }
type CodexHostLogEntry = Omit<HostLogEntry, 'event'> & {
  event: HostLogEntry['event'] | 'conversation.user' | 'conversation.assistant' | 'export.truncated' | 'conversation.truncated' | 'conversation.untimed'
  turn_id?: string; item_id?: string; attempt_id?: string
  text?: string; error_detail?: string; error_stack?: string
  omitted_count?: number
  truncated_fields?: string[]
  run_bound?: true
}

/** Runs inside the existing desktop renderer, never in a new App Server. */
export async function codexOperation(input: any, readEvidence = workflowTurnEvidence, logEntry?: typeof hostLogEntry): Promise<any> {
  const host = globalThis as any
  // Discovery must not invoke arbitrary accessors or derived signal reads in
  // the application's renderer. Those reads can subscribe, compute and grow
  // the very Maps being traversed.
  const data = (value: any, key: string): any => {
    for (let depth = 0; value && depth < 6; depth++, value = Object.getPrototypeOf(value)) {
      const descriptor = Object.getOwnPropertyDescriptor(value, key)
      if (descriptor) return 'value' in descriptor ? descriptor.value : undefined
    }
  }
  const signalValue = (cell: any) => {
    // Only writable host signals are eligible. Recent desktops keep their
    // snapshot in an own data property. Calling get() can subscribe the renderer.
    if (typeof data(cell, 'set') !== 'function') return
    const last = Object.getOwnPropertyDescriptor(cell, 'last')
    if (last && 'value' in last) return last.value
    const atom = data(cell, 'atom'), store = data(cell, 'store')
    if (!atom || !Object.hasOwn(atom, 'init')) return
    const get = data(store, 'get')
    if (typeof get === 'function') return get.call(store, atom)
  }
  const capable = (value: any) => { try { return value && typeof value === 'object'
    && ['getHostId', 'getConversation', 'startTurn', 'interruptConversation'].every(key => typeof data(value, key) === 'function')
    && data(value, 'getHostId').call(value) === 'local' } catch { return false } }
  // Recent desktops keep the manager outside the renderer. The existing host
  // connection holds its RPC client; the separate config-only RPC is not a
  // conversation manager and must not be admitted by its hostId alone.
  const rpcManager = (state: any) => {
    const client = data(state, 'client'), rpc = data(client, 'rpc')
    if (typeof data(state, 'status') !== 'string' || data(client, 'hostId') !== 'local' || typeof rpc !== 'function') return null
    return {
      __lazymindRpc: rpc,
      getHostId: () => 'local',
      getConversation: (id: string) => rpc.getConversation(id),
      getStreamRole: (id: string) => rpc.getStreamRole(id),
      startTurn: (id: string, request: any) => rpc.startTurn(id, request),
      interruptConversation: (id: string, reason: string, turn: string) => rpc.interruptConversation(id, reason, turn),
    }
  }
  const dispose = (value: any) => { if (typeof value?.[Symbol.dispose] === 'function') value[Symbol.dispose]() }
  let manager = host.__lazymindCodexManager
  if (!capable(manager)) {
    manager = null
    const now = performance.now()
    const previous = host.__lazymindCodexDiscovery
    const discoveryVersion = 4
    if (previous?.version === discoveryVersion && now < previous.retryAt) {
      if (input.kind === 'probe') return { ready: false }
      throw new Error('Codex native conversation interface is unavailable')
    }
    host.__lazymindCodexDiscovery = { version: discoveryVersion, retryAt: now + 5000 }
    // A short renderer budget is independent of the CDP/Node timeout: closing
    // a timed-out socket cannot interrupt JavaScript already running here.
    const deadline = now + 12
    let remaining = 4000
    const available = () => remaining-- > 0 && performance.now() < deadline
    const roots: any[] = []
    if (host.__codexRoot?._internalRoot?.current) roots.push(host.__codexRoot._internalRoot.current)
    for (const element of Array.from(document.querySelectorAll('#root, #app, body > div'))) {
      for (const key of Object.keys(element)) {
        if (key.startsWith('__reactContainer$') || key.startsWith('__reactFiber$')) roots.push((element as any)[key])
      }
    }
    const fibers = new Set<any>(), values = new Set<any>()
    const find = (value: any, depth: number): any => {
      try {
        if (!value || typeof value !== 'object' || values.has(value) || !available()) return null
        values.add(value)
        if (capable(value)) return value
        // Current desktop stores managers in existing signal cells, behind the
        // React hook's client ref. WeakMap internals are not enumerable.
        const bindings = data(data(value, 'node'), 'familyBindings')
        if (bindings instanceof Map) {
          let count = 0
          const size = Math.min(bindings.size, 256)
          for (const [definition, family] of bindings) {
            if (count++ >= size || !available()) break
            if (data(definition, 'kind') !== 'signal-family') continue
            if (!(family instanceof Map)) continue
            // The native manager registry is a primitive signal keyed by host.
            // Read only its existing local slot, never every computed cell.
            const current = signalValue(data(family.get('local'), 'value'))
            if (!current) continue
            if (capable(current)) return current
            const remote = rpcManager(current)
            if (remote) return remote
          }
          return null
        }
        if (!depth || value instanceof Node || data(value, '$$typeof') || ('tag' in value && 'memoizedState' in value)) return null
        let count = 0
        if (value instanceof Map) {
          const size = Math.min(value.size, 256)
          for (const entry of value.values()) {
            if (count++ >= size || !available()) break
            const found = find(entry, depth - 1); if (found) return found
          }
        } else for (const key in value) {
          if (count++ >= 256 || !available()) break
          const descriptor = Object.getOwnPropertyDescriptor(value, key)
          if (!descriptor || !('value' in descriptor)) continue
          const found = find(descriptor.value, depth - 1); if (found) return found
        }
      } catch { /* Ignore inaccessible browser objects; inspect other hooks. */ }
      return null
    }
    while (roots.length && !manager && available()) {
      const fiber = roots.pop()
      if (!fiber || fibers.has(fiber)) continue
      fibers.add(fiber)
      if (fiber.sibling) roots.push(fiber.sibling)
      if (fiber.child) roots.push(fiber.child)
      let hook = fiber.memoizedState
      for (let i = 0; hook && i < 160 && !manager; i++, hook = hook.next) manager = find(hook.memoizedState, 2)
      if (!manager) manager = find(fiber.memoizedProps?.value, 2)
      let dependency = fiber.dependencies?.firstContext
      for (let i = 0; dependency && i < 30 && !manager; i++, dependency = dependency.next) manager = find(dependency.memoizedValue, 2)
    }
    if (!capable(manager)) {
      if (input.kind === 'probe') return { ready: false }
      throw new Error('Codex native conversation interface is unavailable')
    }
    host.__lazymindCodexManager = manager
  }
  const rpc = data(manager, '__lazymindRpc')
  if (rpc) {
    try {
      if (await rpc.getHostId() !== 'local') throw new Error('Unexpected Codex RPC host')
    } catch {
      delete host.__lazymindCodexManager
      if (input.kind === 'probe') return { ready: false }
      throw new Error('Codex native conversation connection is unavailable')
    }
  }
  if (input.kind === 'probe') return { ready: true }
  // The RPC only fences interruption by turn ID. Steering can change Workflow
  // ownership within that same turn after any asynchronous snapshot. Until the
  // host offers conditional interruption, never send Stop using stale evidence.
  if (rpc && input.kind === 'interrupt') return {
    rejected: 'This Codex version cannot safely interrupt a Workflow turn. Stop the current response in Codex.',
  }
  const capture = (state: any, stream?: any, streaming = false, historySubscribed = false) => {
    if (!state || state.id !== input.threadId) return { missing: true as const }
    const history = state.turnHistory?.kind === 'canonical' ? state.turnHistory.history : state.turnHistory
    const records = Array.isArray(history?.islands)
      ? history.islands.flatMap((island: any) => island.entries.map((entry: any) => history.entitiesByKey[entry.value])).filter(Boolean)
      : state?.turns ?? []
    const turns = records.map((turn: any) => ({ id: turn.turnId ?? turn.id, status: turn.status,
      startedAt: turn.turnStartedAtMs ?? turn.startedAtMs,
      finishedAt: turn.turnCompletedAtMs ?? turn.completedAtMs ?? turn.finishedAtMs,
      durationMs: turn.durationMs, itemTimings: turn.itemTimingsById, items: turn.items ?? [],
      prompt: input.kind === 'logs' && input.include_conversation ? turn.params?.input : undefined }))
    if (input.kind !== 'logs') {
      const role = stream?.role
      const ready = state.resumeState === 'resumed'
        && (historySubscribed || (streaming && ['owner', 'follower'].includes(role)))
      return { id: state.id, turns, ready, owner: role === 'owner', ownerScope: rpc ? 'host' as const : 'window' as const,
        active: state.threadRuntimeStatus?.type === 'active' || turns.some((turn: any) => turn.status === 'inProgress') }
    }
    const record = logEntry ?? hostLogEntry
    // Completed histories can keep the call and omit its result body. Only a
    // successful LazyMind call with the exact bound run ID can anchor export.
    const start = turns.findIndex((turn: NativeTurn) => readEvidence(turn).runId === input.run_id
      || turn.items.some(item => item?.type === 'mcpToolCall' && ['lazymind', 'lazymind-workflow'].includes(item.server)
        && ['workflow.state', 'workflow.step.begin', 'workflow.step.claim', 'workflow.step.resume', 'workflow.step.complete'].includes(item.tool)
        && item.status === 'completed' && !item.error && item.result?.isError !== true && item.arguments?.session_id === input.run_id))
    const logs: CodexHostLogEntry[] = []
    let untimedSteering = 0
    const resultsCutoff = input.results_cutoff_ms ?? input.cutoff_ms
    const logId = (value: unknown) => typeof value === 'string' && /^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,127}$/.test(value)
      ? value : undefined
    const isInput = (item: any) => ['userMessage', 'steeringUserMessage', 'steered'].includes(item?.type)
    const limitField = (row: CodexHostLogEntry, field: 'text' | 'error_detail' | 'error_stack', value: unknown, limit: number) => {
      if (typeof value !== 'string' || !value) return
      row[field] = value
      if (value.length > limit) {
        row[field] = value.slice(0, limit).replace(/[\uD800-\uDBFF]$/, '') + '…'
        row.truncated_fields = [...(row.truncated_fields ?? []), field]
      }
    }
    if (start >= 0) for (const turn of turns.slice(start)) {
      const startTime = turn.startedAt ?? input.started_ms
      // Some restored turns only retain the original input in the turn parameters.
      const items = turn.prompt && !turn.items.some(isInput)
        ? [{ type: 'userMessage', input: turn.prompt }, ...turn.items] : turn.items
      // Evidence changes at an input boundary. A later steering instruction
      // cannot give an earlier prompt, response or failure a new owner.
      const evidence: (string | undefined)[] = items.map((item: any) => {
        if (item?.type !== 'mcpToolCall') return
        const run = readEvidence({ ...turn, items: [item] }).runId
        if (item.result?.structuredContent?.ok === false) return
        if (run || item.result != null) return run
        // A restored completion receipt can lack its body. Require the exact execution binding.
        if (['lazymind', 'lazymind-workflow'].includes(item.server) && item.tool === 'workflow.step.complete'
          && item.status === 'completed' && !item.error && item.arguments?.execution_id
          && typeof item.arguments.session_id === 'string') return item.arguments.session_id
      })
      const inputOwnership = new Map<number, string>()
      let segmentStart = -1
      let segmentRuns = new Set<string>()
      for (let index = 0; index <= items.length; index++) {
        if (index === items.length || isInput(items[index])) {
          if (segmentStart >= 0 && segmentRuns.size === 1) inputOwnership.set(segmentStart, [...segmentRuns][0])
          segmentRuns = new Set()
          segmentStart = index
        }
        const run = evidence[index]
        if (run) segmentRuns.add(run)
      }
      const finished = turn.finishedAt ?? (turn.startedAt != null && typeof turn.durationMs === 'number'
        ? turn.startedAt + turn.durationMs : undefined)
      const turnLog = record('agent.turn', finished ?? startTime, input.cutoff_ms, turn.status, undefined, turn.durationMs)
      if (turnLog) logs.push({ ...turnLog, turn_id: logId(turn.id),
        ...(evidence.includes(input.run_id) ? { run_bound: true } : {}) })
      let completed = false
      let activeRun: string | undefined
      for (const [index, item] of items.entries()) {
        const lazyMindTool = item?.type === 'mcpToolCall' && ['lazymind', 'lazymind-workflow'].includes(item.server)
        const runId = lazyMindTool ? item.arguments?.session_id : undefined
        const user = isInput(item)
        const timing = turn.itemTimings?.[item?.id]
        // Post-completion checks can precede the final answer. Only a new input
        // or a different Workflow may change which run owns that answer.
        if (user || (lazyMindTool && (item.tool === 'workflow.start' || (runId && runId !== input.run_id)))) {
          activeRun = undefined
          completed = false
        }
        if (typeof runId === 'string' && runId !== input.run_id) continue
        if (evidence[index]) {
          activeRun = evidence[index]
          const began = item.startedAtMs ?? timing?.startedAtMs ?? turn.startedAt
          completed = item.tool === 'workflow.step.complete' && began <= input.cutoff_ms
        }
        const dialogueRun = user ? inputOwnership.get(index) : activeRun
        if (input.include_conversation === true && dialogueRun === input.run_id && (user || item?.type === 'agentMessage')) {
          const stamp = item.completedAtMs ?? timing?.completedAtMs ?? (user ? item.startedAtMs ?? timing?.startedAtMs
            ?? (item.type === 'userMessage' ? startTime : undefined) : finished)
          const parts = item.text ?? item.content ?? item.input
          const content = typeof parts === 'string' ? parts : Array.isArray(parts)
            ? parts.filter((part: any) => (part?.type === 'text' || part?.type === 'Text') && typeof part.text === 'string')
              .map((part: any) => part.text).join('\n') : ''
          if (content && user && item.type !== 'userMessage' && !stamp) {
            untimedSteering++
          } else if (content && stamp && (user || stamp >= input.started_ms)) {
            // The host can finish its answer after Core has closed the run.
            const final = !user && completed && turn.status === 'completed'
              && index === items.length - 1 && (!item.phase || item.phase === 'final_answer')
            const row = record('agent.turn', stamp, final ? resultsCutoff : input.cutoff_ms)
            if (row) {
              const dialogue: CodexHostLogEntry = { ...row, event: user ? 'conversation.user' : 'conversation.assistant',
                turn_id: logId(turn.id), item_id: logId(item.id), ...(final ? { run_bound: true } : {}) }
              limitField(dialogue, 'text', content, 8192)
              logs.push(dialogue)
            }
          }
        }
        const tool = item?.type === 'mcpToolCall' || item?.type === 'dynamicToolCall' ? item.tool
          : ['commandExecution', 'fileChange', 'webSearch', 'collabAgentToolCall'].includes(item?.type) ? item.type : undefined
        if (!tool) continue
        const status = item.error || item.result?.isError === true || (lazyMindTool && item.result?.structuredContent?.ok === false)
          || (typeof item.exitCode === 'number' && item.exitCode !== 0)
          ? 'failed' : item.status
        const began = item.startedAtMs ?? timing?.startedAtMs
        const reportedDuration = typeof item.durationMs === 'number' && item.durationMs >= 0 ? item.durationMs : undefined
        const resultTime = item.completedAtMs ?? timing?.completedAtMs ?? (began != null && reportedDuration != null
          ? began + reportedDuration : undefined)
        const started = began ?? (resultTime != null && reportedDuration != null ? resultTime - reportedDuration : undefined)
        // Late receipts must have a known start before Workflow finished.
        const callTime = started ?? startTime
        if (callTime > input.cutoff_ms || (resultTime > input.cutoff_ms && started == null)) continue
        const pending = status === 'inProgress' || status === 'in_progress' || resultTime > resultsCutoff
        const elapsed = resultTime != null && started != null ? resultTime - started : undefined
        const duration = resultTime > input.cutoff_ms ? elapsed : reportedDuration ?? elapsed
        const row = record(pending ? 'tool.call' : 'tool.result', pending ? callTime : resultTime ?? callTime,
          pending ? input.cutoff_ms : resultsCutoff, pending ? 'running' : status ?? 'completed', tool, pending ? undefined : duration)
        if (row) {
          // LazyMind's external execution ID is the step attempt ID. Read it
          // only from a tool call explicitly bound to the exported run.
          const attempt = lazyMindTool && runId === input.run_id ? logId(item.arguments?.execution_id ??
            item.result?.structuredContent?.execution?.execution_id) : undefined
          const boundCall = (lazyMindTool && runId === input.run_id)
            || (activeRun === input.run_id && callTime >= input.started_ms)
          const failed = row.status === 'failed' && boundCall
          const result = failed ? item.result : undefined
          let payload = result?.structuredContent
          let failure = failed ? payload?.error ?? item.error : undefined
          // MCP may return an error as a single text block without structuredContent.
          if (!failure && lazyMindTool && result?.isError === true && result.content?.length === 1) {
            const block = result.content[0]
            if (block?.type === 'text' && typeof block.text === 'string') {
              try {
                payload = JSON.parse(block.text)
                failure = payload?.error ?? payload
              } catch {
                failure = block.text
              }
            }
          }
          const detail = typeof failure === 'string' ? failure : failure?.message ?? failure?.error_message
            ?? payload?.error_detail ?? payload?.message ?? (payload?.ok === false ? payload.value : undefined)
            ?? (failed && Number.isInteger(item.exitCode) ? `Process exited with code ${item.exitCode}` : undefined)
          const stack = failure?.stack ?? failure?.stack_trace ?? payload?.error_stack ?? payload?.stack_trace ?? payload?.stack
          const receipt: CodexHostLogEntry = { ...row, turn_id: logId(turn.id), item_id: logId(item.id), attempt_id: attempt }
          limitField(receipt, 'error_detail', detail, 2048)
          limitField(receipt, 'error_stack', stack, 8192)
          logs.push(receipt)
        }
      }
    }
    // Reserve space under the bridge's 1 MiB request limit. Keep independent
    // budgets so a large transcript cannot displace execution receipts.
    const encoder = new TextEncoder()
    const budgets = { execution: 448 * 1024, conversation: 448 * 1024 }
    const omitted = { execution: 0, conversation: 0 }
    const retained = new Set<CodexHostLogEntry>()
    for (const row of [...logs].sort((a, b) => Date.parse(b.time) - Date.parse(a.time))) {
      const source = row.event.startsWith('conversation.') ? 'conversation' : 'execution'
      const size = encoder.encode(JSON.stringify(row)).byteLength + 1
      if (size > budgets[source]) {
        omitted[source]++
        continue
      }
      budgets[source] -= size
      retained.add(row)
    }
    const limited = logs.filter(row => retained.has(row))
    for (const source of ['execution', 'conversation'] as const) {
      if (omitted[source]) limited.push({ time: new Date(input.cutoff_ms).toISOString(),
        event: source === 'execution' ? 'export.truncated' : 'conversation.truncated', omitted_count: omitted[source] })
    }
    if (untimedSteering) limited.push({ time: new Date(input.cutoff_ms).toISOString(),
      event: 'conversation.untimed', omitted_count: untimedSteering })
    return { id: state.id, turns: [], logs: limited }
  }
  if (input.kind === 'logs') {
    // Restored windows can contain only the latest turns. Page back to the
    // run boundary within the CDP timeout, without resuming or editing the chat.
    const deadline = Date.now() + 4000
    for (let page = 0; ; page += 4) {
      const state = await manager.getConversation(input.threadId)
      try {
        const history = state?.turnHistory?.history ?? state?.turnHistory
        const oldest = history?.islands?.[0]?.entries?.find((entry: any) => history.entitiesByKey[entry.value]?.items?.length)
        const turn = history?.entitiesByKey?.[oldest?.value]
        const first = turn?.items?.[0]?.startedAtMs ?? (turn?.items?.[0]?.type === 'userMessage' ? turn.turnStartedAtMs : undefined)
        if (!rpc || state?.id !== input.threadId || history?.isComplete !== false || !oldest
          || (first && first <= input.started_ms) || page >= 40 || Date.now() >= deadline) return capture(state)
        try {
          // Avoid transferring the entire conversation over RPC after every page.
          for (let i = 0; i < 4 && !history.isComplete && Date.now() < deadline; i++) await rpc.loadOlderConversationTurnsPage(input.threadId)
        } catch { return capture(state) }
      } finally { if (rpc) dispose(state) }
    }
  }
  const localSnapshot = () => capture(manager.getConversation(input.threadId), manager.getStreamRole?.(input.threadId), manager.isConversationStreaming?.(input.threadId) === true)
  const snapshot = async () => {
    if (!rpc) return localSnapshot()
    const state = await manager.getConversation(input.threadId)
    let stream: any
    try {
      let historySubscribed = false
      try {
        stream = await manager.getStreamRole(input.threadId)
      } catch (error) {
        if ((error as Error | null)?.message !== "'getStreamRole' is not a function.") throw error
        // Codex uses local history subscriptions to track streaming membership on these builds.
        historySubscribed = await rpc.hasLocalHistorySubscription(input.threadId) === true
      }
      return capture(state, stream, stream != null, historySubscribed)
    } finally { dispose(stream); dispose(state) }
  }
  const current = await snapshot()
  if (current.missing) return current
  if (input.kind === 'read') return current
  if (input.kind === 'start') {
    if (!current.ready) return { rejected: 'Codex conversation is still restoring; no message was sent', retryable: true }
    if (current.active) return { rejected: 'Codex chat is busy; no message was sent' }
    const result = await manager.startTurn(input.threadId, {
      request: { threadId: input.threadId, clientUserMessageId: input.clientId,
        input: [{ type: 'text', text: input.message, text_elements: [] }] },
      context: { inheritThreadSettings: true, useUserMessageAdmission: false, attachments: [], commentAttachments: [] },
    })
    try {
      const turn = result?.turn ?? result?.result?.turn ?? result?.result?.result?.turn
      if (turn?.id || result?.turnId) return { accepted: true, turnId: turn?.id ?? result.turnId }
    } finally { if (rpc) dispose(result) }
    const after = await snapshot()
    if (after.missing) throw new Error('Native turn receipt is uncertain')
    const matches = after.turns.filter((turn: any) => turn.items.some((item: any) => item.type === 'userMessage' && item.clientId === input.clientId))
    if (matches.length !== 1) throw new Error('Native turn receipt is uncertain')
    return { accepted: true, turnId: matches[0].id }
  }
  if (input.kind === 'interrupt') {
    const latest = localSnapshot()
    if (latest.missing) return { interruptedTurnId: null }
    const target = latest.turns.find((turn: any) => turn.id === input.turnId)
    if (!target || target.status !== 'inProgress') return { interruptedTurnId: null }
    // Only the direct interface can recheck live ownership and invoke the
    // manager in the same renderer task, with no intervening RPC round trip.
    if (!latest.owner
      || JSON.stringify(readEvidence(target)) !== input.expectedOwnership) {
      return { rejected: 'Codex execution ownership changed; no interruption was sent' }
    }
    const interrupted = await manager.interruptConversation(input.threadId, 'user-stop', input.turnId)
    return { interruptedTurnId: interrupted ?? null }
  }
  throw new Error('Unknown Codex operation')
}

export function nativeExpression(input: object) {
  return `(input => (${codexOperation.toString()})(input, ${workflowTurnEvidence.toString()}, ${hostLogEntry.toString()}))(${JSON.stringify(input)})`
}

export class CodexNative {
  constructor(private port: number) {}
  private evaluate(id:string,input:object,signal:AbortSignal):Promise<any> {
    return windowCdp(this.port,id).evaluate(nativeExpression(input),signal,(input as any).kind==='start'?30000:8000)
  }
  async probe(signal:AbortSignal) {
    const windows=await codexTargets(this.port,signal)
    const results=await Promise.allSettled(windows.map(window=>this.evaluate(window.id,{kind:'probe'},signal)))
    const ready=results.some(result=>result.status==='fulfilled'&&result.value?.ready===true)
    // A failed CDP evaluation says nothing about native interface compatibility.
    // Preserve valid capability evidence from any reachable chat window without
    // exposing transport errors or letting a closed detached window hide a healthy one.
    const reachable=results.some(result=>result.status==='fulfilled'&&result.value?.ready===false)
    const issue=ready?'':!windows.length?'control_window_unavailable':reachable?'capability_unavailable':'cdp_unavailable'
    return {ready,window_count:windows.length,issue}
  }
  private async locate(threadId:string,signal:AbortSignal, read?: HostLogRead) {
    const windows=await codexTargets(this.port,signal)
    const results=await Promise.allSettled(windows.map(async window=>({id:window.id,state:await this.evaluate(window.id,{...read,kind:read?'logs':'read',threadId},signal) as NativeThread&{missing?:boolean; logs?:HostLogEntry[]}})))
    const matches=results.flatMap(result=>result.status==='fulfilled'&&!result.value.state?.missing&&result.value.state?.id===threadId?[result.value]:[])
    if (read) {
      const history = matches.find(match => match.state.logs?.length)
      if (history) return history
    }
    const owners=matches.filter(match=>match.state.owner)
    // RPC clients in main/detached windows observe the same local host manager.
    // Their repeated owner reports are not independent window owners. Preserve
    // the conflict check for legacy managers and mixed interface generations.
    if(owners.length>1&&!owners.every(match=>match.state.ownerScope==='host'))throw Error('Codex reports conflicting owners for this chat')
    const selected=(owners.length?owners:matches).sort((a,b)=>a.id.localeCompare(b.id))[0]
    if(!selected)throw Error('Open the original Codex chat before continuing')
    return selected
  }
  async read(threadId:string,signal:AbortSignal):Promise<NativeThread> {return (await this.locate(threadId,signal)).state}
  async readLogs(read: HostLogRead, signal: AbortSignal): Promise<HostLogEntry[]> {
    return (await this.locate(read.driver_session_id, signal, read)).state.logs ?? []
  }
  async visible(threadId:string,signal:AbortSignal):Promise<boolean> {
    const windows=await codexTargets(this.port,signal)
    const results=await Promise.allSettled(windows.map(window=>windowCdp(this.port,window.id).evaluate<{session_id?:string;available?:boolean}>(sessionExpression(),signal)))
    return results.some(result=>result.status==='fulfilled'&&result.value?.available!==false&&result.value?.session_id===threadId)
  }
  async presented(threadId:string,signal:AbortSignal):Promise<boolean> {
    const windows=await codexTargets(this.port,signal)
    const expression=`(async()=>{const panel=window.__lazymindCodexWorkflowTail;if(panel?.session!==${JSON.stringify(threadId)})return false;const state=await panel.probeStatus?.();return window.__lazymindCodexWorkflowTail===panel&&panel.session===${JSON.stringify(threadId)}&&state?.session_id===${JSON.stringify(threadId)}&&state?.status==='mounted'&&state?.page_status==='ready'})()`
    const results=await Promise.allSettled(windows.map(window=>windowCdp(this.port,window.id).evaluate<boolean>(expression,signal)))
    return results.some(result=>result.status==='fulfilled'&&result.value===true)
  }
  private async mutate(input:{kind:string;threadId:string;clientId?:string;message?:string;turnId?:string;expectedOwnership?:string},signal:AbortSignal) {
    const target=await this.locate(input.threadId,signal)
    // Never retry a mutation in another window after an uncertain response.
    return this.evaluate(target.id,input,signal)
  }
  start(threadId:string,clientId:string,message:string,signal:AbortSignal) {return this.mutate({kind:'start',threadId,clientId,message},signal)}
  interrupt(threadId:string,turnId:string,expectedOwnership:string,signal:AbortSignal) {return this.mutate({kind:'interrupt',threadId,turnId,expectedOwnership},signal)}
}
