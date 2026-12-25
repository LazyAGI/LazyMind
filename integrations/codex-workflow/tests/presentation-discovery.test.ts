import {runInNewContext} from 'node:vm'
import {afterEach, expect, it, vi} from 'vitest'
import {JSDOM} from 'jsdom'
import {presentationWindowLoop, type PresentationStatus} from '../src/presentation'
import {prepareCodexBrowser} from '../src/presentation-surface'

let dom: JSDOM
const manager = {pages:{getWebview(){},disposeHost(){}},getSnapshot(){}}
function fixture(html: string) {
  dom = new JSDOM(html, {url:'app://-/index.html'})
  vi.stubGlobal('window', dom.window)
  vi.stubGlobal('document', dom.window.document)
}
afterEach(() => {dom?.window.close();vi.unstubAllGlobals();vi.restoreAllMocks();vi.useRealTimers()})
it('uses the existing preloaded browser module without fetching wrappers', async () => {
  fixture('<link href="app://-/assets/app-initial-old.js">')
  const fetcher = vi.fn(); vi.stubGlobal('fetch', fetcher)
  const load = vi.fn(async (url:string) => url.includes('/app-initial-') ? {minified:manager} : {})
  await prepareCodexBrowser(load)
  expect(fetcher).not.toHaveBeenCalled()
  expect(load).toHaveBeenCalledWith('app://-/assets/app-initial-old.js')
})
it('finds the browser behind index and app-main wrappers without preload links', async () => {
  fixture('<script type="module" src="app://-/assets/index-new.js"></script>')
  const fetcher = vi.fn(async (url:string) => new Response(url.includes('/index-')
    ? 'import("./app-main-new.js")' : 'import{a}from"./app-initial-new.js"'))
  vi.stubGlobal('fetch', fetcher)
  const load = vi.fn(async (url:string) => url.includes('/app-initial-') ? {minified:manager} : {})
  await Promise.all([prepareCodexBrowser(load),prepareCodexBrowser(load)])
  expect(fetcher).toHaveBeenCalledTimes(2)
  expect(load).toHaveBeenCalledTimes(3)
  expect(load).toHaveBeenCalledWith('app://-/assets/app-initial-new.js')
  await prepareCodexBrowser(load)
  expect(fetcher).toHaveBeenCalledTimes(2)
})
it('does not traverse unrelated modules, remote scripts, or cycles and backs off failures', async () => {
  fixture('<script type="module" src="https://example.com/assets/index-bad.js"></script><script type="module" src="app://-/assets/index-local.js"></script>')
  const fetcher = vi.fn(async () => new Response('import("./app-main-local.js");import("./unrelated.js");import("https://example.com/app-initial-bad.js")'))
  vi.stubGlobal('fetch', fetcher)
  const load = vi.fn(async (_url:string) => ({}))
  await expect(prepareCodexBrowser(load)).rejects.toThrow('module is unavailable')
  await expect(prepareCodexBrowser(load)).rejects.toThrow('cooling down')
  expect(fetcher).toHaveBeenCalledTimes(2)
  expect(load.mock.calls.map(([url]) => url)).toEqual([
    'app://-/assets/index-local.js', 'app://-/assets/app-main-local.js',
  ])
})
it('bounds legacy wrapper source size before discovering further modules', async () => {
  fixture('<script type="module" src="app://-/assets/index-new.js"></script>')
  vi.stubGlobal('fetch', vi.fn(async () => new Response('x'.repeat(65537))))
  const load = vi.fn(async () => ({}))
  await expect(prepareCodexBrowser(load)).rejects.toThrow('exceeds discovery limit')
  expect(load).toHaveBeenCalledOnce()
  await expectReported('discovery-limit')
})
it('reports the wrapper read timeout even when the module imported successfully', async () => {
  fixture('<script type="module" src="/assets/index-old.js"></script>')
  const timer = new AbortController()
  vi.spyOn(AbortSignal, 'timeout').mockReturnValue(timer.signal)
  vi.stubGlobal('fetch', async () => { timer.abort(); throw timer.signal.reason })
  await expect(prepareCodexBrowser(async () => ({}))).rejects.toThrow()
  await expectReported('discovery-timeout')
})

it('finds the initialized browser in a loaded Rspack runtime without executing factories', async () => {
  fixture('<script type="module" src="app://-/assets/782259.7a3e865ee5.js"></script><script type="module" src="app://-/assets/348410.fcfef000d0.js"></script>')
  const browserFactory = function () { return 'getWebview disposeHost getSnapshot' }
  const unrelatedGetter = vi.fn(() => { throw Error('must not read unrelated getters') })
  const browserGetter = vi.fn(() => manager)
  const namespace = Object.defineProperty({}, 'minified', {get: browserGetter, enumerable:true})
  const runtime = Object.assign(vi.fn(), {
    c: {unrelated: {exports:Object.defineProperty({}, 'value', {get:unrelatedGetter})}, browser:{exports:namespace}},
    m: {unrelated: () => {}, browser:browserFactory, unloaded:browserFactory},
  })
  const fetcher = vi.fn(); vi.stubGlobal('fetch', fetcher)
  const load = vi.fn(async (url:string) => url.includes('/348410.') ? {__webpack_require__:runtime} : {__webpack_modules__:{}})
  await prepareCodexBrowser(load)
  expect((window as any).__lazymindCodexBrowser).toBe(manager)
  expect(load).toHaveBeenCalledTimes(2)
  expect(browserGetter).toHaveBeenCalledOnce()
  expect(unrelatedGetter).not.toHaveBeenCalled()
  expect(runtime).not.toHaveBeenCalled()
  expect(fetcher).not.toHaveBeenCalled()
})

it('ignores remote numeric entries and uninitialized browser factories', async () => {
  fixture('<script type="module" src="https://example.com/assets/123.abc.js"></script><script type="module" src="app://-/assets/123.abc.js"></script>')
  const runtime = Object.assign(vi.fn(), {c:{},m:{browser:()=>'getWebview disposeHost getSnapshot'}})
  const load = vi.fn(async () => ({__webpack_require__:runtime}))
  await expect(prepareCodexBrowser(load)).rejects.toThrow('module is unavailable')
  expect(load).toHaveBeenCalledOnce()
  expect(load).toHaveBeenCalledWith('app://-/assets/123.abc.js')
  expect(runtime).not.toHaveBeenCalled()
})

it.each([
  ['rejection', true],
  ['timeout', true],
  ['timeout', false],
] as const)('tries named entries after a numeric %s (found=%s)', async (failure, found) => {
  fixture('<script type="module" src="/assets/123.stale.js"></script><link href="/assets/app-initial-old.js">')
  vi.useFakeTimers()
  vi.stubGlobal('fetch', async () => new Response(''))
  const load = vi.fn(async (url:string) => {
    if (url.includes('/app-initial-')) return found ? {manager} : {}
    if (failure === 'rejection') throw Error('entry replaced')
    return new Promise<never>(() => {})
  })
  const result = prepareCodexBrowser(load)
  const check = found ? expect(result).resolves.toBeUndefined() : expect(result).rejects.toThrow('module is unavailable')
  await vi.advanceTimersByTimeAsync(2000)
  await check
  expect(load).toHaveBeenCalledTimes(2)
  if (found) expect((window as any).__lazymindCodexBrowser).toBe(manager)
  else await expectReported('discovery-timeout')
})

it('skips duplicate URLs, failed imports and already inspected runtimes', async () => {
  fixture(['1.stale', '1.stale', '2.first', '3.alias', '4.valid', '5.unneeded']
    .map(name => `<script type="module" src="/assets/${name}.js"></script>`).join(''))
  const read = vi.fn(() => undefined)
  const partial = Object.assign(vi.fn(), {
    c:{a:{exports:Object.defineProperty({}, 'value', {get:read})}},
    m:{a:()=>'getWebview disposeHost getSnapshot'},
  })
  const complete = Object.assign(vi.fn(), {c:{b:{exports:{manager}}},m:{b:()=>'getWebview disposeHost getSnapshot'}})
  const load = vi.fn(async (url:string) => {
    if (url.includes('stale')) throw Error('unavailable')
    return {__webpack_require__:url.includes('valid') ? complete : partial}
  })
  await prepareCodexBrowser(load)
  expect(read).toHaveBeenCalledOnce()
  expect(load).toHaveBeenCalledTimes(4)
  expect((window as any).__lazymindCodexBrowser).toBe(manager)
})

it.each([
  ['1.first', '2.stalled'],
  ['index-first', 'app-main-stalled'],
])('shares a deadline starting at %s and retries after a stalled import', async (first, stalled) => {
  fixture([first, stalled].map(name => '<script type="module" src="/assets/' + name + '.js"></script>').join(''))
  vi.stubGlobal('fetch', async () => new Response(''))
  vi.useFakeTimers()
  const load = vi.fn(async (url:string) => {
    if (url.includes('first')) return new Promise<Record<string, never>>(resolve => setTimeout(() => resolve({}), 1500))
    return new Promise<never>(() => {})
  })
  const failures = [prepareCodexBrowser(load), prepareCodexBrowser(load)]
    .map(attempt => expect(attempt).rejects.toThrow('module is unavailable'))
  await vi.advanceTimersByTimeAsync(2000)
  expect((window as any).__lazymindCodexBrowserDiscovery.pending).toBeUndefined()
  await Promise.all(failures)
  expect(load).toHaveBeenCalledTimes(2)
  await expectReported('discovery-timeout')
  await expect(prepareCodexBrowser(load)).rejects.toThrow('cooling down')
  await vi.advanceTimersByTimeAsync(5000)
  const runtime = Object.assign(vi.fn(), {c:{b:{exports:{manager}}},m:{b:()=>'getWebview disposeHost getSnapshot'}})
  await prepareCodexBrowser(async () => ({__webpack_require__:runtime, manager}))
  expect((window as any).__lazymindCodexBrowser).toBe(manager)
})

it.each([
  ['runtime-not-found', async () => ({__webpack_modules__:{}})],
  ['module-load-failed', async () => { throw Error('private loader details') }],
  ['browser-service-not-found', async () => ({__webpack_require__:Object.assign(vi.fn(), {c:{},m:{}})})],
] as const)('reports %s through the panel loop during discovery cooldown', async (reason, load) => {
  fixture('<script type="module" src="/assets/1.app.js"></script>')
  await expect(prepareCodexBrowser(load)).rejects.toThrow('module is unavailable')
  await expectReported(reason)
})

async function expectReported(reason: string) {
  const stop = new AbortController()
  const reports: PresentationStatus[] = []
  const cdp = {async evaluate<T>(expression:string, signal:AbortSignal): Promise<T> {
    if (expression.includes('?.wait(')) return new Promise<T>((_, reject) => {
      signal.addEventListener('abort', () => reject(signal.reason), {once:true})
    })
    if (expression.includes('function readPresentationSession(')) return {session_id:'chat',epoch:'epoch'} as T
    return runInNewContext(expression, {window, document})
  }}
  await presentationWindowLoop(cdp, async () => ({status:'bound', runId:'run'}), '', stop.signal, report => {
    reports.push(report)
    stop.abort()
  })
  expect(reports[0]).toMatchObject({status:'renderer-unavailable', page_status:reason, run_id:'run'})
}

it('shares the cached factory source limit across runtimes and backs off after failure', async () => {
  fixture('<script type="module" src="/assets/1.abc.js"></script><script type="module" src="/assets/2.xyz.js"></script>')
  const factory = Function('return "' + 'x'.repeat(1024 * 1024) + '"')
  const large = Object.fromEntries(Array.from({length:17},(_,i)=>['large'+i,factory]))
  const cache = Object.fromEntries(Object.keys(large).map(id=>[id,{exports:{}}]))
  const browser = () => 'getWebview disposeHost getSnapshot'
  const getter = vi.fn(() => manager)
  const first = Object.assign(vi.fn(), {c:cache, m:large})
  const second = Object.assign(vi.fn(), {
    c: {...cache,browser:{exports:Object.defineProperty({},'value',{get:getter})}},
    m: {...large,browser},
  })
  const load = vi.fn(async (url:string) => ({__webpack_require__:url.includes('/1.') ? first : second}))
  await expect(prepareCodexBrowser(load)).rejects.toThrow('module is unavailable')
  await expect(prepareCodexBrowser(load)).rejects.toThrow('cooling down')
  await expectReported('discovery-limit')
  expect(getter).not.toHaveBeenCalled()
  expect(load).toHaveBeenCalledTimes(2)
})
