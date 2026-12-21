import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type { GoalService } from '@deepseek-ai/dsh-goal'
import type {} from '@deepseek-ai/dsh-api-session-controller'
import type { SessionId } from '@deepseek-ai/dsh-session'
import { createHash } from 'node:crypto'
import type { RuntimeAdapter } from '../../workflow-agent-core/src/adapter'
import { object } from '../../workflow-agent-core/src/protocol'
import { canReturnResult } from './tool-registry'
import { eventRun } from './events'
import { hostLogEntry, type HostLogEntry, type HostLogRead } from '../../workflow-agent-core/src/log-record'

/** DSH SDK translation only. Core owns execution admission; the shared coordinator gates automatic turns. */
export function dshRuntime(ctx: Context, serverName: string, webUrl: string): RuntimeAdapter<Agent> {
  let goals: GoalService | undefined
  ctx.inject(['goals'], goalCtx => {
    goals = goalCtx.goals
    goalCtx.effect(() => () => { goals = undefined })
  })
  function goalReason(runId: string, revision: number, stopped = false) {
    const run = createHash('sha256').update(runId).digest('hex').slice(0, 16)
    return `lazymind-${stopped ? 'stopped' : 'review'}-${run}-r${revision}`
  }

  function inputSeq(events: readonly { type: string; seq: number; data: unknown }[], requestId: string): number {
    for (const event of events) {
      if (event.type !== 'user/message') continue
      const source = object(object(event.data)?.message)?.source ?? object(event.data)?.source
      if (object(source)?.rpcId === requestId) return event.seq
    }
    return 0
  }

  async function reconcile(sessionId: string, actionId: string, caller: AbortSignal): Promise<number> {
    const controller = new AbortController()
    try {
      const frames = ctx.sessionController.follow({ address: { kind: 'session', sessionId: sessionId as SessionId }, maxMessages: 100 }, AbortSignal.any([caller, controller.signal]))
      for await (const frame of frames) {
        if (frame.type !== 'snapshot') continue
        const scan = (records: typeof frame.records) => inputSeq(records.flatMap(record => record.type === 'event' ? [record.event] : []), actionId)
        let found = scan(frame.records)
        let records = frame.records
        let more = frame.hasMore
        while (!found && more) {
          const seqs = records.map(record => record.event.seq)
          if (!seqs.length) break
          const page = await ctx.sessionController.page({ address: { kind: 'session', sessionId: sessionId as SessionId },
            throughSeq: frame.cursor, beforeSeq: Math.min(...seqs), maxMessages: 100 }, AbortSignal.any([caller, controller.signal]))
          records = page.records
          found = scan(records)
          more = page.hasMore
        }
        return found
      }
      return 0
    } finally { controller.abort() }
  }

  async function readLogs(read: HostLogRead, signal: AbortSignal): Promise<HostLogEntry[]> {
    const address = { kind: 'session' as const, sessionId: read.driver_session_id as SessionId }
    for await (const frame of ctx.sessionController.follow({ address, maxMessages: 100 }, signal)) {
      if (frame.type !== 'snapshot') continue
      if (frame.header.id !== address.sessionId) return []
      const matchesRun = (event: unknown) => eventRun(event, serverName, webUrl)?.runId === read.run_id
      let records = [...frame.records]
      let hasMore = frame.hasMore
      while (hasMore && records.length && records[0].event.time >= read.started_ms - 1000) {
        signal.throwIfAborted()
        const beforeSeq = records[0].event.seq
        const page = await ctx.sessionController.page({ address, throughSeq: frame.cursor, beforeSeq, maxMessages: 100 }, signal)
        if (!page.records.length || page.records[0].event.seq >= beforeSeq) break
        records = [...page.records, ...records]
        hasMore = page.hasMore
      }
      const events = records.flatMap(record => record.type === 'event' ? [record.event] : [])
      if (!events.some(matchesRun)) return []
      const logs: HostLogEntry[] = []
      const calls = new Map<unknown, { time: number; name: unknown }>()
      const resultsCutoff = read.results_cutoff_ms ?? read.cutoff_ms
      for (const event of events) {
        if (event.time < read.started_ms || event.time > resultsCutoff) continue
        const data = object(event.data)
        if (event.type === 'tool/call' || event.type === 'tool/ptc-dispatch-start') {
          if (event.time > read.cutoff_ms) continue
          const id = data?.callId ?? data?.subCallId
          if (id != null) calls.set(id, { time: event.time, name: data?.name })
          const row = hostLogEntry('tool.call', event.time, read.cutoff_ms, 'running', data?.name)
          if (row) logs.push(row)
        } else if (event.type === 'tool/result' || event.type === 'tool/ptc-dispatch') {
          const message = object(data?.message)
          const blocks = Array.isArray(message?.content) ? message.content.map(object) : [message]
          for (const block of blocks) {
            const call = calls.get(data?.subCallId ?? block?.toolCallId ?? block?.callId ?? message?.toolCallId)
            if (event.time > read.cutoff_ms && !call) continue
            const failed = data?.error != null || data?.isError === true || block?.isError === true
            const row = hostLogEntry('tool.result', event.time, resultsCutoff, failed ? 'failed' : 'completed',
              call?.name ?? data?.name ?? block?.toolName ?? message?.toolName, call && event.time - call.time)
            if (row) logs.push(row)
          }
        }
      }
      return logs
    }
    return []
  }

  function parent(agent: Agent): Agent | undefined {
    // Before DSH 0.2.2-rc.2, the Agent registry tracked runtime parents.
    const agents = ctx.agents as typeof ctx.agents & { isOwnedBy?(id: SessionId, owner: Agent): boolean }
    if (typeof agents.isOwnedBy === 'function') {
      return agents.list().find(candidate => candidate !== agent && agents.isOwnedBy!(agent.session.id, candidate))
    }
    // Newer hosts own this relation in the subagent runtime. A Session fork's
    // durable parent is not authority to share its creator's Workflow binding.
    const subagents = ctx.get('subagents') as { rootOf?(agent: Agent): Agent } | undefined
    if (typeof subagents?.rootOf !== 'function' && agent.session.header.origin === 'subagent') {
      throw new Error('DSH subagent runtime ownership is unavailable')
    }
    const root = subagents?.rootOf?.(agent)
    return root === agent ? undefined : root
  }

  return {
    cancellation: 'session',
    readLogs,
    id: agent => agent.session.id,
    parent,
    isLive: agent => ctx.agents.get(agent.session.id) === agent,
    isRunning: agent => agent.status === 'running',
    activeTurn(agent) {
      const events = agent.session.ownEvents()
      for (let index = events.length - 1; index >= 0; index--) {
        const event = events[index]
        if (event.type === 'turn/end') return undefined
        if (event.type === 'turn/start') return { turn: event.data.turn, startSeq: event.seq }
      }
    },
    history: agent => [...agent.session.ownEvents()].map(event => ({
      seq: event.seq, time: event.time, user: event.type === 'user/message', run: eventRun(event, serverName, webUrl),
    })),
    canReturnResult: agent => canReturnResult(ctx.tools, agent),
    goal: agent => goals?.get(agent),
    suspendGoal(agent, input) {
      const goal = goals?.get(agent)
      if (goals && goal?.phase === 'active' && goal.activation === 'armed' && (!input.goalId || input.goalId === goal.id)) {
        goals.block(agent, goal, { code: goalReason(input.runId, goal.revision + 1, input.continuation === 'stopped'),
          message: input.continuation === 'awaiting_executor' ? 'LazyMind is executing this workflow step.' : 'This LazyMind workflow needs user action before automatic work can continue.' })
      }
    },
    resumeGoal(agent, runId) {
      const goal = goals?.get(agent)
      if (goals && goal?.phase === 'blocked' && [goalReason(runId, goal.revision), goalReason(runId, goal.revision, true)].includes(goal.blockedReason?.code ?? '')) goals.resume(agent, goal)
    },
    async resolve(sessionId) {
      const result = await ctx.sessionController.resolveAgent(sessionId as SessionId)
      return 'error' in result ? { error: result.error.message } : { agent: result.agent }
    },
    async prompt(agent, input, signal) {
      await ctx.sessionController.prompt({ sessionId: agent.session.id,
        requestId: input.actionId as Parameters<typeof ctx.sessionController.prompt>[0]['requestId'],
        mode: 'queue', content: [{ type: 'text', text: input.message }],
      }, signal)
      return inputSeq(agent.session.snapshotEvents(), input.actionId)
    },
    cancel: agent => { ctx.sessionController.cancel({ sessionId: agent.session.id }) },
    reconcile,
    warn: message => ctx.logger.warn(message),
  }
}
