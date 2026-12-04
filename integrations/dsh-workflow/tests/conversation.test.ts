import { createHmac } from 'node:crypto'
import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type { ToolDefinition, ToolRunContext } from '@deepseek-ai/dsh-tools'
import { expect, it, vi } from 'vitest'
import { pollNativeConversations, managedThreadId, nativeConversation, nativeConversationTool } from '../src/conversation'

function agent(id: string, events: unknown[], origin?: string): Agent {
  return { session: { id, header: { id, cwd: '/write', createdAt: 0, origin }, ownEvents: () => events } } as unknown as Agent
}
const user = (id: string, text: string) => ({ type: 'user/message', seq: 1, time: 1,
  data: { id, source: { kind: 'user' }, content: [{ type: 'text', text }] } })
const assistant = (text: string) => ({ type: 'assistant/message', seq: 2, time: 2, data: { message:
  { content: [{ type: 'reasoning', text: 'private' }, { type: 'tool-call', name: 'lookup' }, { type: 'text', text }] } } })

it('projects the native root thread, retaining user-visible turns and titles', () => {
  const events = [{ type: 'turn/start', data: {}, time: 0 }, user('one', 'first'),
    ...['agent-instructions', 'runtime-context', 'skill-catalog', 'time-context'].map(kind => ({
      type: 'user/message', data: { source: { kind }, content: [{ type: 'text', text: 'internal context' }] }, time: 1,
    })), assistant('answer 1'), { type: 'turn/start', data: {}, time: 3 },
    { type: 'user/message', data: { source: { kind: 'system' }, content: [{ type: 'text', text: 'internal' }] }, time: 4 },
    assistant('internal response'), user('two', 'second'), assistant('answer 2'), { type: 'session/title', data: { title: 'Shared thread' }, time: 7 }]
  const root = agent('root', events)
  expect(nativeConversation(root.session)).toMatchObject({ thread_id: 'root', display_name: 'Shared thread',
    turns: [{ turn_id: 'one', user: 'first', assistant: 'answer 1' }, { turn_id: 'two', user: 'second', assistant: 'answer 2' }] })
  expect(nativeConversation(agent('worker', events, 'subagent').session)).toBeUndefined()
})

it('signs actual runtime context and replaces injected fields without altering model arguments', async () => {
  const root = agent('native-root-2', [user('native-user', 'hello')])
  const execute = vi.fn(async (_: unknown, _exec: unknown) => ({}))
  const original = { name: 'mcp__lazymind__workflow_list_6fc624ade2b2', execute, output: {} } as unknown as ToolDefinition
  const pairing = { connector_id: 'dsh-test', token: 'fixture-secret' }
  const wrapped = nativeConversationTool(original, pairing)
  const args = Object.freeze({ limit: 1, __lazymind_dsh_source: 'spoof' })
  await wrapped.execute(args, { agent: root } as ToolRunContext)
  const sent = execute.mock.calls[0][0] as { limit: number; __lazymind_dsh_source: { body: string; mac: string } }
  expect(sent.limit).toBe(1)
  expect(JSON.parse(sent.__lazymind_dsh_source.body)).toMatchObject({ thread_id: 'native-root-2', turn_id: 'native-user', tool: original.name })
  expect(sent.__lazymind_dsh_source.mac).toBe(createHmac('sha256', pairing.token).update(sent.__lazymind_dsh_source.body).digest('hex'))
  expect(args.__lazymind_dsh_source).toBe('spoof')
  expect(wrapped.output.presentationMeta?.({}, {})).toMatchObject({ lazymind_conversation_connector: pairing.connector_id })
})

it('backfills ordinary visible sessions and retries failures without duplicating unchanged sessions', async () => {
  vi.useFakeTimers()
  const lifetime = new AbortController()
  const pairing = { connector_id: 'paired', token: 'secret' }
  const row = (sessionId: string, seq = 2) => ({
    sessionId, updatedAt: 1, blank: false, running: false, projections: { asOfSeq: seq },
  })
  const rows = [row('retry'), row('plain'), row(managedThreadId('job', pairing)),
    { ...row('worker'), origin: 'subagent' }, { ...row('draft'), blank: true }, { ...row('live'), running: true }]
  const list = vi.fn(async () => ({ items: rows }))
  const readSession = vi.fn(async (id: string) => ({
    session: { id, createdAt: 0 }, inheritedEventCount: 1,
    events: [user('parent', 'inherited'), user('one', id), assistant('answer'),
      { type: 'turn/start', time: 3, data: {} },
      { ...user('followup', id), data: { ...user('followup', id).data, source: { kind: 'user', rpcId: managedThreadId('run', pairing) } } },
      assistant('already streamed by LazyMind')],
  }))
  const sync = vi.fn(async (_snapshot: { thread_id: string }) => {}).mockRejectedValueOnce(new Error('temporarily offline'))
  const ctx = { sessionController: { list }, sessionQuery: { readSession }, logger: { warn: vi.fn() } }
  const done = pollNativeConversations(ctx as unknown as Context, pairing, sync, lifetime.signal)
  try {
    await vi.advanceTimersByTimeAsync(0)
    expect(sync.mock.calls.map(([snapshot]) => snapshot.thread_id)).toEqual(['retry', 'plain'])
    expect(sync.mock.calls[1][0]).toMatchObject({ turns: [{ turn_id: 'one', user: 'plain', assistant: 'answer' }] })
    rows[1] = row('plain', 5)
    rows[5].running = false
    await vi.advanceTimersByTimeAsync(30_000)
    expect(sync.mock.calls.map(([snapshot]) => snapshot.thread_id)).toEqual(['retry', 'plain', 'retry', 'plain', 'live'])
    expect(readSession.mock.calls.map(([id]) => id)).toEqual(['retry', 'plain', 'retry', 'plain', 'live'])
  } finally {
    lifetime.abort()
    await done
    vi.useRealTimers()
  }
})
