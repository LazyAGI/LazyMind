import { setTimeout as delay } from 'node:timers/promises'
import type { LookupBinding, UIAdapter, WatchView } from '../../workflow-agent-core/src/adapter'
import { runPresentation, type PresentationStatus as WindowStatus } from '../../workflow-agent-core/src/presentation'
import { CdpClient } from '../../workflow-agent-core/node/cdp'
import { installTailFollow } from '../../workflow-agent-core/renderer/tail-follow'
import { codexTargets, windowCdp } from './windows'
import { readCodexChat, readCodexView, readPresentationSession } from './presentation-view'
import { prepareCodexBrowser, createCodexSurface } from './presentation-surface'

export interface PresentationTarget { session_id: string | null; run_id: string; frame_url: string; mount_id: string; epoch: string }
export interface PresentationStatus extends WindowStatus { target_id?: string; window_count?: number; windows?: PresentationStatus[] }

/** Serialized with its two helpers; mutates presentation only. */
export function mountPresentation(target: PresentationTarget, readView = readCodexView, followTail = installTailFollow, makeSurface = createCodexSurface) {
  const host = window as any, key = '__lazymindCodexWorkflowTail', version = 'codex-tail-v6-composer-spacer'
  const gate = host.__lazymindCodexPresentationSession
  const viewAtMount = gate?.read()
  if (!viewAtMount?.available || viewAtMount.epoch !== target.epoch || viewAtMount.session_id !== target.session_id) return { status: 'stale' }
  const previous = host[key]
  if (!target.run_id) { previous?.dispose(); return { status: 'unbound' } }
  const url = new URL(target.frame_url)
  if (url.protocol !== 'http:' || !['localhost', '127.0.0.1'].includes(url.hostname)
    || url.username || url.password || url.pathname !== '/v1/codex/frame' || url.search || url.hash
    || !/^[a-zA-Z0-9_-]{1,256}$/.test(target.run_id) || !/^[a-zA-Z0-9-]{20,80}$/.test(target.mount_id)) throw Error('Invalid presentation target')
  if (previous?.version === version && previous.session === target.session_id && previous.run === target.run_id && previous.origin === url.origin) {
    previous.sync()
    const state = previous.status()
    return state.status === 'mounted' ? { ...state, status: 'reused' } : state
  }
  previous?.dispose()
  const locate = () => { const view = readView(); return view && view.session === target.session_id ? view : null }
  const initial = locate()
  if (!initial) return { status: 'layout-unavailable' }
  let scroller = initial.scroller
  const panel = document.createElement('section')
  const bottomMargin = 24
  panel.dataset.lazymindWorkflowTail = initial.session
  panel.setAttribute('aria-label', 'LazyMind Workflow')
  panel.style.cssText = `box-sizing:border-box;position:relative;flex:none;margin:16px auto ${bottomMargin}px;width:calc(100% - 32px);max-width:var(--thread-body-max-width,var(--thread-content-max-width,760px));overflow:hidden;border:0;border-radius:12px;`
  const surface = makeSurface({ ...target, session_id: initial.session }, url, receive, () => sync())
  panel.append(surface.element)
  let disposed = false, expanded = false, collapsed = false, layoutReady = false, pageStatus = 'loading', queued = false
  let follower: ReturnType<typeof installTailFollow> | undefined, followedContent: HTMLElement | undefined
  let observedShell: Element | undefined
  let observedLayout: Array<Element | null> = []
  function ownsSession() { return host.__lazymindCodexPresentationSession === gate && gate.read().session_id === target.session_id }
  function current() { return ownsSession() && gate.read().available }
  function size() { surface.element.style.height = collapsed ? '64px' : 'clamp(360px, 60vh, 640px)' }
  function bounds() {
    const view = locate(), shell = view?.scroller.parentElement
    if (!shell) return null
    const r = shell.getBoundingClientRect(), left = Math.max(0, r.left) + 12, top = Math.max(0, r.top) + 12
    const right = Math.min(window.innerWidth, r.right) - 12, bottom = Math.min(window.innerHeight, r.bottom) - 12
    return right > left && bottom > top ? { left, top, width: right - left, height: bottom - top } : null
  }
  function reply(data: object) { if (!disposed && current()) surface.reply(data) }
  function setExpanded(next: boolean) {
    if (expanded === next || next && !bounds()) return
    expanded = next
    if (next) {collapsed=false;reply({type:'lazymind.workflow.collapse',collapsed})}
    surface.setExpanded(next);size();sync()
  }
  function sync() {
    if (disposed) return
    if (!ownsSession()) { dispose(); return }
    const view = locate()
    if (!view) {
      layoutReady = false; panel.hidden = true; follower?.dispose(); surface.sync({x:0,y:0,width:0,height:0},{x:0,y:0,width:0,height:0},false)
      if (expanded) { setExpanded(false); reply({ type: 'lazymind.workflow.expansion', expanded }) }
      return
    }
    if (scroller !== view.scroller) {
      scroller.removeEventListener('scroll', sync)
      scroller = view.scroller
      scroller.addEventListener('scroll', sync, { passive: true })
      follower?.dispose()
    }
    layoutReady = true; panel.hidden = false
    const following = follower && followedContent === view.content ? follower.status().following
      : view.scroller.scrollHeight - view.scroller.clientHeight - view.scroller.scrollTop <= 24
    // Keep the panel and any extra clearance ahead of Codex's end snap target.
    const anchor = view.spacer ?? view.content.querySelector(':scope > [data-thread-end-snap-target]')
    if (panel.parentElement !== view.content || panel.nextElementSibling !== anchor) {
      follower?.dispose()
      const move = (view.content as any).moveBefore
      if (panel.isConnected && typeof move === 'function') move.call(view.content, panel, anchor)
      else view.content.insertBefore(panel, anchor)
    }
    if (!follower || follower.status().disposed || followedContent !== view.content) {
      follower?.dispose(); followedContent = view.content
      follower = followTail(view.scroller, view.content, panel, following, '[data-thread-scroll-footer] button[class~="group/scroll-to-bottom"]')
    }
    const shell = scroller.parentElement!
    const footerSelector = '[data-thread-scroll-footer]'
    const footer = scroller.querySelector(footerSelector) ?? shell.querySelector(footerSelector)
    if (observedShell !== shell) {
      observedShell = shell
      structure.disconnect()
      structure.observe(shell, { childList: true, subtree: true })
    }
    const layout = [shell, scroller, view.transcript, view.spacer, footer]
    if (resize && layout.some((element, index) => element !== observedLayout[index])) {
      resize.disconnect()
      for (const element of layout) if (element) resize.observe(element)
      observedLayout = layout
    }

    const viewport = scroller.getBoundingClientRect()
    const viewportTop = Math.max(0, viewport.top)
    const viewportBottom = Math.max(viewportTop, Math.min(window.innerHeight, viewport.bottom))
    const input = footer?.getBoundingClientRect()
    const clipBottom = input && input.height > 0 && input.bottom > viewportTop
      ? Math.max(viewportTop, Math.min(viewportBottom, input.top)) : viewportBottom

    // At the end of the transcript, the panel's margin and Codex's spacer both
    // count toward the space below the guest. Add only what is still covered.
    const nativeClearance = (view.spacer?.getBoundingClientRect().height ?? 0) + bottomMargin
    const extraClearance = Math.max(0, Math.ceil(viewport.bottom - clipBottom - nativeClearance))
    const panelBottomAtEnd = viewport.bottom - nativeClearance - extraClearance
    const maxHeight = Math.max(0, Math.floor(panelBottomAtEnd - viewportTop))
    const padding = `${extraClearance}px`
    const heightLimit = `${maxHeight}px`
    if (panel.style.paddingBottom !== padding || surface.element.style.maxHeight !== heightLimit) {
      const scroll = follower.status()
      const keepBottom = !scroll.dragging && scroll.distanceFromBottom <= 2
      panel.style.paddingBottom = padding
      surface.element.style.maxHeight = heightLimit
      if (keepBottom) scroller.scrollTop = Math.max(0, scroller.scrollHeight - scroller.clientHeight)
      else follower.align()
    }

    const placeholder = surface.element.getBoundingClientRect()
    const expandedRect = expanded ? bounds() : null
    if (expanded && !expandedRect) {
      setExpanded(false)
      reply({ type: 'lazymind.workflow.expansion', expanded })
      return
    }
    const rect = expandedRect ?? placeholder
    const clip = expandedRect ? { x: rect.left, y: rect.top, width: rect.width, height: rect.height }
      : { x: Math.max(0, viewport.left), y: viewportTop, width: viewport.width, height: clipBottom - viewportTop }
    const visible = rect.width > 0 && rect.height > 0 && clip.height > 0
      && rect.top + rect.height > clip.y && rect.top < clip.y + clip.height
    surface.sync({x:rect.left,y:rect.top,width:rect.width,height:rect.height},clip,visible)
  }
  function receive(data: any) {
    if (disposed || !current() || data?.sessionId !== target.run_id || data.bridgeId !== target.mount_id) return
    if (data.type === 'lazymind.workflow.frame-status' && ['loading','ready','frontend-unavailable','load-timeout'].includes(data.status)) {
      pageStatus = data.status
      if (pageStatus === 'ready') { reply({ type: 'lazymind.workflow.expansion', expanded }); reply({ type: 'lazymind.workflow.collapse', collapsed }) }
    } else if (data.type === 'lazymind.workflow.toggle-expand') {
      setExpanded(!expanded); reply({ type: 'lazymind.workflow.expansion', expanded })
    } else if (data.type === 'lazymind.workflow.toggle-collapse') {
      if (expanded) { setExpanded(false); reply({ type: 'lazymind.workflow.expansion', expanded }) }
      collapsed = !collapsed; size(); sync(); reply({ type: 'lazymind.workflow.collapse', collapsed })
    }
  }
  function status() { return { status: !layoutReady ? 'layout-unavailable' : panel.isConnected ? 'mounted' : 'detached', page_status: pageStatus, session_id: target.session_id, run_id: target.run_id, expanded, collapsed } }
  const resize = typeof ResizeObserver === 'function' ? new ResizeObserver(sync) : null
  const structure = new MutationObserver(() => {
    if (queued || disposed) return
    queued = true; queueMicrotask(() => { queued = false; sync() })
  })
  const unsubscribe = gate.subscribe(sync)
  function dispose() {
    if (disposed) return
    disposed = true; unsubscribe(); resize?.disconnect(); structure.disconnect(); follower?.dispose()
    window.removeEventListener('resize', sync); scroller.removeEventListener('scroll', sync)
    surface.dispose()
    panel.remove()
    if (host[key]?.dispose === dispose) delete host[key]
  }
  async function probeStatus() {
    if(disposed||!current())return undefined
    const latest=await surface.probeStatus()
    if(disposed||!current())return undefined
    if(latest)receive(latest)
    sync()
    return status()
  }
  host[key] = { version, session: target.session_id, run: target.run_id, origin: url.origin, sync, status, probeStatus, dispose }
  window.addEventListener('resize', sync); scroller.addEventListener('scroll', sync, {passive:true})
  size(); sync()
  return status()
}

export function sessionExpression() { return `(${readPresentationSession.toString()})(${readCodexChat.toString()})` }
export function presentationExpression(target: PresentationTarget) {
  const mount = `(${mountPresentation.toString()})(${JSON.stringify(target)},()=>(${readCodexView.toString()})(${readCodexChat.toString()}),${installTailFollow.toString()},${createCodexSurface.toString()})`
  if (!target.run_id) return mount
  // CDP discards renderer exceptions. Keep the stable status and report only
  // the discovery category, never an exception message or a module URL.
  return `(async()=>{
    try { await (${prepareCodexBrowser.toString()})() }
    catch { return {status:'renderer-unavailable',page_status:window.__lazymindCodexBrowserDiscovery?.reason} }
    return ${mount}
  })()`
}
export const cleanupPresentation = 'window.__lazymindCodexWorkflowTail?.dispose(); window.__lazymindCodexPresentationSession?.dispose()'

function watchView(cdp: Pick<CdpClient, 'evaluate'>, reportIssue: (status: string) => void): WatchView {
  return async (report, signal) => {
    let epoch: string | undefined
    while (!signal.aborted) {
      try {
        if (epoch) await cdp.evaluate(`window.__lazymindCodexPresentationSession?.wait(${JSON.stringify(epoch)})`, signal)
        const view = await cdp.evaluate<ReturnType<typeof readPresentationSession>>(sessionExpression(), signal)
        if (view?.available !== false && view?.epoch) {
          epoch = view.epoch
          report({ chatId: view.session_id, epoch })
          continue
        }
        if (!signal.aborted) reportIssue('view-unavailable')
      } catch {
        if (!signal.aborted) reportIssue('host-offline')
      }
      epoch = undefined
      try { await delay(1000, undefined, { signal }) } catch { break }
    }
  }
}

export async function presentationWindowLoop(cdp: Pick<CdpClient, 'evaluate'>, lookupBinding: LookupBinding, frameUrl: string,
  signal: AbortSignal, report: (status: WindowStatus) => void) {
  const ui: UIAdapter = {
    async syncPanel(view, target, active) {
      const result = await cdp.evaluate<{ status: string; page_status?: string }>(presentationExpression({
        session_id: view.chatId, epoch: view.epoch, run_id: target?.runId ?? '', frame_url: target?.frameUrl ?? '', mount_id: crypto.randomUUID(),
      }), active)
      if (result.status === 'renderer-unavailable') {
        return { status: 'layout-unavailable', issue: result.status, pageStatus: result.page_status }
      }
      const status = result.status === 'unbound' ? 'unmounted' : result.status
      return { status: status === 'unmounted' || status === 'mounted' || status === 'reused' || status === 'stale' ? status : 'layout-unavailable',
        pageStatus: result.page_status }
    },
  }
  try {
    await runPresentation({ watchView: watchView(cdp, status => report({ status, checked_at: Date.now() })), lookupBinding, ui, frameUrl, signal, report })
  } finally {
    await cdp.evaluate(cleanupPresentation, AbortSignal.timeout(2000)).catch(() => {})
    report({ status: 'disabled', checked_at: Date.now() })
  }
}

export async function cleanupCodexPresentations(port:number,signal:AbortSignal) {
  const windows=await codexTargets(port,signal)
  await Promise.allSettled(windows.map(window=>windowCdp(port,window.id).evaluate(cleanupPresentation,signal)))
}

/** One delivery worker; a separate presentation loop for every chat window. */
export async function presentationLoop(port:number,lookupBinding:LookupBinding,bridgeURL:string,
  signal:AbortSignal,report:(status:PresentationStatus)=>void) {
  const entries=new Map<string,{stop:AbortController;task:Promise<void>;status:PresentationStatus}>()
  const closing=new Map<string,Promise<void>>()
  const frameUrl = new URL('/v1/codex/frame', bridgeURL).href
  function publish() {
    const windows=[...entries.values()].map(entry=>entry.status)
    const mounted=windows.filter(window=>window.status==='mounted')
    const selected=mounted.find(window=>window.page_status==='frontend-unavailable'||window.page_status==='load-timeout')
      ??mounted.find(window=>window.page_status==='ready')??mounted[0]??windows[0]
    report({status:selected?.status??'waiting-window',page_status:selected?.page_status,checked_at:Date.now(),window_count:windows.length,windows})
  }
  try {
    while(!signal.aborted) {
      try {
        const targets=await codexTargets(port,signal),ids=new Set(targets.map(target=>target.id))
        for(const [id,entry]of entries)if(!ids.has(id)) {
          entry.stop.abort()
          entries.delete(id)
          closing.set(id, entry.task.finally(() => { closing.delete(id) }))
        }
        for(const target of targets) {
          if(entries.has(target.id)||closing.has(target.id))continue
          const stop=new AbortController(),entry={stop,task:Promise.resolve(),status:{status:'starting',target_id:target.id,checked_at:Date.now()} as PresentationStatus}
          entries.set(target.id,entry)
          entry.task=presentationWindowLoop(windowCdp(port,target.id),lookupBinding,frameUrl,AbortSignal.any([signal,stop.signal]),status=>{
            entry.status={...status,target_id:target.id}
            if(entries.get(target.id)===entry)publish()
          })
        }
        publish()
      }catch{if(!signal.aborted)report({status:'host-offline',checked_at:Date.now(),window_count:entries.size,windows:[...entries.values()].map(entry=>entry.status)})}
      try{await delay(1000,undefined,{signal})}catch{break}
    }
  }finally{
    for(const entry of entries.values())entry.stop.abort()
    await Promise.allSettled([...entries.values()].map(entry=>entry.task).concat([...closing.values()]))
    report({status:'disabled',checked_at:Date.now(),window_count:0,windows:[]})
  }
}
