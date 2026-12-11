import type { HostLogEntry, HostLogRead } from './log-record'
import type { RunLink } from './protocol'

/** Use only when the host definitely did not receive the input. */
export class AdmissionRejected extends Error {}

/** A is an opaque host agent handle. Only delivery is required of every host. */
export interface RuntimeAdapter<A> {
  readLogs?(read: HostLogRead, signal: AbortSignal): Promise<HostLogEntry[]>
  /** Current adapters support session interruption or no interruption. */
  readonly cancellation: 'none' | 'session'
  id(agent: A): string
  /** Optional observation capabilities used by hosts with turn/tool hooks. */
  parent?(agent: A): A | undefined
  isLive?(agent: A): boolean
  isRunning?(agent: A): boolean
  activeTurn?(agent: A): { turn: number; startSeq: number } | undefined
  history?(agent: A): readonly HostEvent[]
  canReturnResult?(agent: A): boolean
  goal?(agent: A): { id: string; createdAt: number } | undefined
  suspendGoal?(agent: A, input: { runId: string; goalId?: string; continuation: string }): void
  resumeGoal?(agent: A, runId: string): void
  resolve(sessionId: string): Promise<{ agent: A } | { error: string }>
  /** Host availability only. Runs before claiming a pending continuation; never reads Workflow eligibility. */
  ready?(sessionId: string, signal: AbortSignal): Promise<boolean>
  /** Resolves after host admission, not after execution. Throws if admission is uncertain. */
  prompt(agent: A, input: { actionId: string; message: string }, signal: AbortSignal): Promise<number>
  /** Session cancellation is called only through the host ownership guard. */
  cancel(agent: A): void | Promise<void>
  /** Optional durable event evidence; absence never licenses an uncertain retry. */
  /** Exact durable input event sequence, or zero if no evidence was found. */
  reconcile?(sessionId: string, actionId: string, signal: AbortSignal): Promise<number>
  warn(message: string): void
}

export interface HostEvent {
  seq: number
  time: number
  user: boolean
  run?: RunLink | null
}

export interface HostInput { user: boolean; requestId?: string }

export interface ToolCall<A> {
  agent?: A
  /** Normalized Workflow operation; null for ordinary host tools. */
  operation: string | null
  arguments?: unknown
  signal: AbortSignal
  callId: string
  nested?: boolean
}

export interface PanelView { chatId: string | null; epoch: string }
export interface PanelTarget { runId: string; frameUrl: string }
export type WatchView = (report: (view: PanelView) => void, signal: AbortSignal) => Promise<void>
export type BindingResult = { status: 'bound'; runId: string } | { status: 'unbound' | 'access-denied' | 'unavailable'; retryAt?: number }
export type LookupBinding = (chatId: string, signal: AbortSignal) => Promise<BindingResult>
export type PanelResult = 'mounted' | 'reused' | 'unmounted' | 'stale' | 'layout-unavailable'
export interface PanelSyncResult { status: PanelResult; pageStatus?: string; issue?: string }

export interface UIAdapter {
  syncPanel(view: PanelView, target: PanelTarget | null, signal: AbortSignal): Promise<PanelSyncResult>
}
