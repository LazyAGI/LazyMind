import {afterEach,expect,it,vi} from 'vitest'
import {JSDOM} from 'jsdom'
import {startPresentationFrame} from '../src/presentation-frame'
let dom:JSDOM
afterEach(()=>{dom?.window.dispatchEvent(new dom.window.Event('pagehide'));dom?.window.close();vi.unstubAllGlobals()})
it('relays native guest controls only from its own frontend and validates host replies',async()=>{
 const mount=crypto.randomUUID()
 dom=new JSDOM('<meta name="lazymind-workflow-frontend" content="http://localhost:8090"><meta name="lazymind-workflow-downloads" content="browser"><p id="notice"></p><button id="retry"></button><iframe id="workflow"></iframe>',{url:`http://127.0.0.1:19091/v1/codex/frame#run=run&mount=${mount}&native=1`})
 const window=dom.window as any
 for(const key of ['window','document','location','parent'])vi.stubGlobal(key,window[key])
 vi.stubGlobal('fetch',vi.fn(async()=>({ok:true})))
 startPresentationFrame();await Promise.resolve();await Promise.resolve()
 const frame=document.querySelector<HTMLIFrameElement>('#workflow')!
 expect(new URL(frame.src).searchParams.get('hostOrigin')).toBe('http://127.0.0.1:19091')
 expect(new URL(frame.src).searchParams.get('downloadHostOrigin')).toBe('http://127.0.0.1:19091')
 const post=vi.spyOn(frame.contentWindow!,'postMessage'),bridge=window.__lazymindWorkflowFrame
 frame.dispatchEvent(new window.Event('load'))
 expect(bridge.drain().some((event:any)=>event.status==='ready')).toBe(true)
 // Draining the notification must not erase readiness for a late probe.
 expect(bridge.status()).toMatchObject({status:'ready',sessionId:'run',bridgeId:mount})
 const data={type:'lazymind.workflow.toggle-collapse',sessionId:'run'}
 window.dispatchEvent(new window.MessageEvent('message',{source:frame.contentWindow,origin:'https://other.example',data}))
 window.dispatchEvent(new window.MessageEvent('message',{source:frame.contentWindow,origin:'http://localhost:8090',data}))
 const toggles=bridge.drain().filter((x:any)=>x.type==='lazymind.workflow.toggle-collapse')
 expect(toggles).toEqual([{...data,bridgeId:mount}])
 bridge.receive({type:'lazymind.workflow.collapse',sessionId:'other',bridgeId:mount,collapsed:true})
 expect(post).not.toHaveBeenCalled()
 bridge.receive({type:'lazymind.workflow.collapse',sessionId:'run',bridgeId:mount,collapsed:true})
 expect(post).toHaveBeenCalledWith(expect.objectContaining({collapsed:true}),'http://localhost:8090')
})

it.each([
 { outcome: 'saved', locale: 'zh-CN', labels: ['选择保存位置', '取消'] },
 { outcome: 'cancelled', locale: 'en-US', labels: ['Choose save location', 'Cancel'] },
 { outcome: 'failed', locale: 'en-US', labels: ['Choose save location', 'Cancel'] },
])('opens the Codex save window in $locale and reports $outcome', async ({ outcome, locale, labels }) => {
 const mount = crypto.randomUUID(), requestId = crypto.randomUUID()
 dom = new JSDOM('<meta name="lazymind-workflow-frontend" content="http://localhost:8090"><p id="notice"></p><iframe id="workflow"></iframe>', {
   url: `http://127.0.0.1:19091/v1/codex/frame#run=run&mount=${mount}&native=1`,
 })
 const window = dom.window
 for (const key of ['window', 'document', 'location', 'parent', 'Blob', 'DOMException'] as const) vi.stubGlobal(key, window[key])
 vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true })))
 window.HTMLDialogElement.prototype.showModal = function () { this.setAttribute('open', '') }
 window.HTMLDialogElement.prototype.close = function () { this.removeAttribute('open') }
 const writable = { write: vi.fn(async () => {}), close: vi.fn(async () => {}), abort: vi.fn(async () => {}) }
 if (outcome === 'failed') writable.write.mockRejectedValueOnce(new Error('disk error'))
 const picker = vi.fn(async () => ({ createWritable: async () => writable }))
 if (outcome === 'cancelled') picker.mockRejectedValueOnce(new window.DOMException('', 'AbortError'))
 Object.assign(window, { showSaveFilePicker: picker })
 startPresentationFrame()
 await Promise.resolve(); await Promise.resolve()
 const iframe = document.querySelector<HTMLIFrameElement>('#workflow')!
 const post = vi.spyOn(iframe.contentWindow!, 'postMessage')
 const blob = new Blob(['run log'])
 window.dispatchEvent(new window.MessageEvent('message', {
   source: iframe.contentWindow, origin: 'http://localhost:8090',
   data: { type: 'lazymind.workflow.download', bridgeId: mount, requestId, action: 'save', filename: 'run.zip', blob, locale },
 }))
 const dialog = document.querySelector<HTMLDialogElement>('dialog[open]')!
 expect(dialog.textContent).toContain('run.zip')
 expect(Array.from(dialog.querySelectorAll('button'), button => button.textContent)).toEqual(labels)
 expect(picker).not.toHaveBeenCalled()
 dialog.querySelector('button')!.click()
 await vi.waitFor(() => expect(post).toHaveBeenCalledWith(expect.objectContaining({
   type: 'lazymind.workflow.download.result', bridgeId: mount, requestId, ok: outcome === 'saved',
   ...(outcome === 'cancelled' ? { cancelled: true } : {}),
   ...(outcome === 'failed' ? { error: 'Could not save the file. Try again.' } : {}),
 }), 'http://localhost:8090'))
 expect(picker).toHaveBeenCalledWith({ suggestedName: 'run.zip' })
 if (outcome === 'saved') {
   expect(writable.write).toHaveBeenCalledWith(blob)
   expect(writable.close).toHaveBeenCalled()
 }
 expect(document.querySelector('dialog')).toBeNull()
})
