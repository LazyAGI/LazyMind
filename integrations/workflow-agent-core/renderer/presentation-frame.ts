/** Runs in the shared loopback wrapper; the original run page owns auth/editing. */
export function startPresentationFrame() {
  const params = new URLSearchParams(location.hash.slice(1))
  const run = params.get('run') || '', bridgeId = params.get('mount') || ''
  const native = parent === window && params.get('native') === '1'
  if (!/^[a-zA-Z0-9_-]{1,256}$/.test(run) || !/^[a-zA-Z0-9-]{20,80}$/.test(bridgeId) || parent === window && !native) return
  const events: object[] = []
  let currentStatus = 'loading'
  const emit = (data: object) => {
    if (native) { if (events.length < 100) events.push(data) }
    else parent.postMessage(data, '*')
  }
  const frame = document.querySelector<HTMLIFrameElement>('#workflow')!
  const notice = document.querySelector<HTMLElement>('#notice')!
  const retry = document.querySelector<HTMLButtonElement>('#retry')
  // Assistant Bridge supplies the current configured frontend on every load.
  const base = new URL(document.querySelector<HTMLMetaElement>('meta[name="lazymind-workflow-frontend"]')!.content)
  if (!['http:', 'https:'].includes(base.protocol) || base.username || base.password || base.search || base.hash) return
  const url = new URL(`${base.href.replace(/\/$/, '')}/workflow-runs/${run}/embed`)
  url.searchParams.set('hostOrigin', location.origin)
  const hostDownloads = native || document.querySelector<HTMLMetaElement>('meta[name="lazymind-workflow-downloads"]')?.content !== 'browser'
  if (hostDownloads) {
    url.searchParams.set('downloadHostOrigin', location.origin)
    url.searchParams.set('downloadBridgeId', bridgeId)
  // Generated HTML previews can use detached Blob links; this is still needed
  // without MCP Apps. Leave the old offscreen frame-clock workaround disabled.
    if (!native) url.searchParams.set('workbuddyBlobDownloads', '1')
  }
  const pending = new Map<string, number>()
  let closed = false, loading = false, navigating = false
  let retryTimer: number | undefined, loadTimer: number | undefined
  let probe: AbortController | undefined
  const snapshot = () => ({ type: 'lazymind.workflow.frame-status', status: currentStatus, sessionId: run, bridgeId })
  const report = (status: string) => { currentStatus = status; emit(snapshot()) }
  function show(status: string, text: string, canRetry: boolean) {
    notice.hidden = false; notice.textContent = text
    if (retry) retry.hidden = !canRetry
    report(status)
  }
  async function load() {
    if (closed || loading) return
    loading = true
    window.clearTimeout(retryTimer); window.clearTimeout(loadTimer)
    show('loading', '正在载入 Workflow…', false)
    probe = new AbortController()
    const timeout = window.setTimeout(() => probe?.abort(), 5000)
    try {
      // Only check that the frontend is reachable. Authentication, run access,
      // editing and saving remain entirely inside the original Workflow page.
      await fetch(url.origin + '/', { mode: 'no-cors', cache: 'no-store', credentials: 'omit', signal: probe.signal })
      if (closed) return
      navigating = true
      frame.src = url.href
      loadTimer = window.setTimeout(() => {
        show('load-timeout', 'Workflow 页面尚未载入，可重试。', true)
      }, 15000)
    } catch {
      if (closed) return
      show('frontend-unavailable', 'LazyMind 页面服务暂时不可用，恢复后将自动载入。', true)
      retryTimer = window.setTimeout(() => { void load() }, 5000)
    } finally { window.clearTimeout(timeout); loading = false }
  }
  const childTypes = new Set(['lazymind.workflow.toggle-expand', 'lazymind.workflow.toggle-collapse'])
  const hostTypes = new Set(['lazymind.workflow.expansion', 'lazymind.workflow.collapse'])
  function receiveHost(data: any) {
    if (!data || data.bridgeId !== bridgeId || data.sessionId !== run) return
    if (hostTypes.has(data.type)) frame.contentWindow?.postMessage(data, url.origin)
    if (data.type === 'lazymind.workflow.download.result' && pending.has(data.requestId)) {
      window.clearTimeout(pending.get(data.requestId)); pending.delete(data.requestId)
      frame.contentWindow?.postMessage(data, url.origin)
    }
  }
  if (native) (window as any).__lazymindWorkflowFrame = {
    drain: () => events.splice(0), receive: receiveHost, status: snapshot,
  }
  async function readHostLogs(requestId: string, grant: string) {
    let payload: object = { ok: false }
    try {
      const response = await fetch(`/v1/workflow-runs/${run}/host-logs`, {
        method: 'POST', mode: 'same-origin', credentials: 'omit', redirect: 'error', cache: 'no-store',
        headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ grant }),
        signal: AbortSignal.timeout(16_000),
      })
      const result = await response.json()
      payload = response.ok ? { ok: true, result } : { ok: false, code: result?.code }
    } catch { /* The run page shows the missing-source warning. */ }
    if (!closed) frame.contentWindow?.postMessage({
      type: 'lazymind.workflow.host-logs.result', bridgeId, requestId, ...payload,
    }, url.origin)
  }
  // The run page is cross-origin. Open the picker in the native guest's
  // top-level wrapper, where a click can grant transient user activation.
  let cancelNativeSave: (() => void) | undefined
  function nativeDownload(data: { requestId: string; action: string; filename: unknown; blob: unknown; locale?: unknown }) {
    const english = typeof data.locale === 'string' && /^en(?:-|$)/i.test(data.locale)
    const labels = english ? {
      title: 'Save file',
      choose: 'Choose save location',
      cancel: 'Cancel',
      unsupported: 'This Codex panel does not support the save dialog.',
      invalid: 'The export file is invalid.',
      busy: 'Finish the current save first.',
      timeout: 'Timed out waiting for a save location.',
      failed: 'Could not save the file. Try again.',
    } : {
      title: '保存文件',
      choose: '选择保存位置',
      cancel: '取消',
      unsupported: '当前 Codex 面板不支持保存窗口。',
      invalid: '无法保存无效的导出文件。',
      busy: '请先完成当前保存。',
      timeout: '等待选择保存位置超时。',
      failed: '保存文件失败，请重试。',
    }
    const respond = (result: object) => {
      if (!closed) frame.contentWindow?.postMessage({
        type: 'lazymind.workflow.download.result', bridgeId, requestId: data.requestId, ...result,
      }, url.origin)
    }
    const picker = (window as Window & {
      showSaveFilePicker?: (options: { suggestedName: string }) => Promise<FileSystemFileHandle>
    }).showSaveFilePicker
    if (typeof picker !== 'function') {
      respond({ ok: false, error: labels.unsupported })
      return
    }
    if (data.action === 'capabilities') { respond({ ok: true }); return }
    const { filename, blob } = data
    if (data.action !== 'save' || !(blob instanceof Blob) || typeof filename !== 'string'
      || !filename || filename.length > 255 || filename === '.' || filename === '..'
      || /[\\/\x00-\x1f]/.test(filename) || blob.size === 0) {
      respond({ ok: false, error: labels.invalid })
      return
    }
    if (cancelNativeSave) { respond({ ok: false, error: labels.busy }); return }
    const dialog = document.createElement('dialog')
    dialog.setAttribute('aria-label', labels.title)
    dialog.style.cssText = 'max-width:min(440px,85%);border:1px solid GrayText;border-radius:10px;padding:16px;font:14px system-ui'
    const description = document.createElement('p')
    description.style.overflowWrap = 'anywhere'
    description.textContent = filename
    const save = document.createElement('button')
    save.textContent = labels.choose
    const cancel = document.createElement('button')
    cancel.textContent = labels.cancel
    cancel.style.marginInlineStart = '8px'
    dialog.append(description, save, cancel)
    document.body.append(dialog)
    let finished = false
    const finish = (result: object) => {
      if (finished) return
      finished = true
      window.clearTimeout(timeout)
      cancelNativeSave = undefined
      dialog.close()
      dialog.remove()
      respond(result)
    }
    const timeout = window.setTimeout(() => finish({ ok: false, error: labels.timeout }), 305_000)
    cancelNativeSave = () => finish({ ok: false, cancelled: true })
    cancel.onclick = cancelNativeSave
    dialog.addEventListener('cancel', event => { event.preventDefault(); cancelNativeSave?.() })
    const saveFile = async () => {
      save.disabled = true
      cancel.disabled = true
      try {
        const file = await picker.call(window, { suggestedName: filename })
        if (finished) return
        const writable = await file.createWritable()
        try {
          if (finished) { await writable.abort(); return }
          await writable.write(blob)
          if (finished) { await writable.abort(); return }
          await writable.close()
        } catch (error) {
          await writable.abort().catch(() => {})
          throw error
        }
        finish({ ok: true })
      } catch (error) {
        if (error instanceof DOMException && error.name === 'AbortError') finish({ ok: false, cancelled: true })
        else finish({ ok: false, error: labels.failed })
      }
    }
    save.onclick = () => { void saveFile() }
    dialog.showModal()
  }
  window.addEventListener('message', event => {
    const data = event.data
    if (!data || typeof data !== 'object') return
    if (event.source === frame.contentWindow && event.origin === url.origin) {
      if (childTypes.has(data.type) && data.sessionId === run) {
        emit({ type: data.type, sessionId: run, bridgeId })
      } else if (hostDownloads && data.type === 'lazymind.workflow.host-logs' && data.bridgeId === bridgeId
        && typeof data.requestId === 'string' && /^[a-zA-Z0-9-]{20,80}$/.test(data.requestId)
        && typeof data.grant === 'string' && data.grant.length > 0 && data.grant.length < 512) {
        void readHostLogs(data.requestId, data.grant)
      } else if (hostDownloads && data.type === 'lazymind.workflow.download' && data.bridgeId === bridgeId
        && typeof data.requestId === 'string' && /^[a-zA-Z0-9-]{20,80}$/.test(data.requestId)) {
        if (native) { nativeDownload(data); return }
        if (pending.has(data.requestId)) return
        pending.set(data.requestId, window.setTimeout(() => pending.delete(data.requestId), 310_000))
        emit({ type: data.type, sessionId: run, bridgeId, requestId: data.requestId,
          action: data.action, filename: data.filename, blob: data.blob })
      } else if (data.type === 'lazymind.workflow.compatibility' && data.bridgeId === bridgeId) {
        notice.hidden = data.status !== 'blob-download-error'
        notice.textContent = `保存失败或取消：${String(data.detail || '请重试').slice(0, 500)}`
      }
      return
    }
    // file:// has an opaque origin. Source + mount ID + run are all required.
    if (!native && event.source === parent) receiveHost(data)
  })
  frame.onload = () => {
    if (closed || !navigating) return
    window.clearTimeout(loadTimer)
    notice.hidden = true
    if (retry) retry.hidden = true
    report('ready')
  }
  if (retry) retry.onclick = () => { void load() }
  window.addEventListener('pagehide', () => {
    closed = true; probe?.abort()
    cancelNativeSave?.()
    window.clearTimeout(retryTimer); window.clearTimeout(loadTimer)
    for (const timer of pending.values()) window.clearTimeout(timer)
    pending.clear()
  }, { once: true })
  void load()
}
