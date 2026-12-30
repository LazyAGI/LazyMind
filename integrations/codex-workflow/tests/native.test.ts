import {afterEach,describe,it,expect,vi} from 'vitest'
import {codexOperation,nativeExpression,selectCodexTarget} from '../src/native'
import {workflowTurnEvidence} from '../src/ownership'
afterEach(()=>{vi.unstubAllGlobals();delete (globalThis as any).__lazymindCodexDiscovery;delete (globalThis as any).__lazymindCodexManager})
describe('Codex renderer native API mapping',()=>{
 const signalFixture=(cell:object, kind='signal-family', host='local')=>{
  const client={node:{familyBindings:new Map([[{kind},new Map([[host,{value:cell}]])]])}}
  vi.stubGlobal('__codexRoot',{_internalRoot:{current:{memoizedState:{memoizedState:{current:client}}}}})
  vi.stubGlobal('document',{querySelectorAll:()=>[]});vi.stubGlobal('Node',class {})
 }
 const rpcFixture=(rpc:any)=>{
  const state={status:'ready',client:{hostId:'local',rpc}}
  const cell={atom:{init:null},store:{get:()=>state},set:vi.fn(),get:vi.fn(()=>{throw Error('must not evaluate cells')})}
  signalFixture(cell)
  return {state,cell}
 }
 it('discovers the desktop RPC in a local signal snapshot and continues the original chat',async()=>{
  const rpc=Object.assign(()=>{},{
   getHostId:vi.fn().mockResolvedValue('local'),
   getConversation:vi.fn().mockResolvedValue({id:'thread',resumeState:'resumed',turns:[]}),
   getStreamRole:vi.fn().mockRejectedValue(new TypeError("'getStreamRole' is not a function.")),
   hasLocalHistorySubscription:vi.fn().mockResolvedValue(true),
   startTurn:vi.fn().mockResolvedValue({turnId:'next'}),
  })
  const forbidden=vi.fn(()=>{throw Error('must not read or write signals')})
  const cell=Object.assign(Object.create({get:forbidden,set:forbidden}),{last:{status:'ready',client:{hostId:'local',rpc}}})
  signalFixture(cell)
  // A reload can happen while the older connector is still backing off.
  vi.stubGlobal('__lazymindCodexDiscovery',{version:3,retryAt:Infinity})
  expect(await (0,eval)(nativeExpression({kind:'probe'}))).toEqual({ready:true})
  expect(rpc.getHostId).toHaveBeenCalledOnce()
  expect(rpc.startTurn).not.toHaveBeenCalled()
  expect(await (0,eval)(nativeExpression({kind:'start',threadId:'thread',clientId:'client',message:'continue'})))
   .toEqual({accepted:true,turnId:'next'})
  expect(rpc.hasLocalHistorySubscription).toHaveBeenCalledWith('thread')
  expect(rpc.startTurn).toHaveBeenCalledOnce()
  expect(forbidden).not.toHaveBeenCalled()
 })
 it.each(['accessor','inherited','read-only','derived','non-local','config-only','foreign RPC'])(
  'rejects an invalid signal snapshot (%s) without evaluating getters',async scenario=>{
   const forbidden=vi.fn(()=>{throw Error('unexpected signal read')})
   const rpc=Object.assign(()=>{},{getHostId:vi.fn().mockResolvedValue(scenario==='foreign RPC'?'remote':'local')})
   const client={hostId:'local',rpc}
   const state={status:'ready',client}
   const cell={get:forbidden,set:scenario==='read-only'?undefined:forbidden}
   if(scenario==='accessor')Object.defineProperty(cell,'last',{get:forbidden})
   else if(scenario==='inherited')Object.setPrototypeOf(cell,{last:state})
   else Object.assign(cell,{last:scenario==='config-only'?client:state})
   signalFixture(cell,scenario==='derived'?'readable-family':'signal-family',scenario==='non-local'?'remote':'local')
   expect(await (0,eval)(nativeExpression({kind:'probe'}))).toEqual({ready:false})
   expect(rpc.getHostId).toHaveBeenCalledTimes(scenario==='foreign RPC'?1:0)
   expect(forbidden).not.toHaveBeenCalled()
   expect((globalThis as any).__lazymindCodexManager).toBeUndefined()
  })
 it('discovers the existing desktop RPC and reads an asynchronous owned conversation',async()=>{
  const disposed=vi.fn(),roleDisposed=vi.fn()
  const rpc=Object.assign(()=>{}, {
   getHostId:vi.fn().mockResolvedValue('local'),
   getConversation:vi.fn().mockImplementation(async()=>({id:'thread',resumeState:'resumed',turnHistory:{kind:'canonical',history:{islands:[{entries:[{value:'t'}]}],entitiesByKey:{t:{turnId:'turn',status:'completed',items:[]}}}},[Symbol.dispose]:disposed})),
   getStreamRole:vi.fn().mockImplementation(async()=>({role:'owner',[Symbol.dispose]:roleDisposed})),
   startTurn:vi.fn(),interruptConversation:vi.fn(),
  })
  const {cell}=rpcFixture(rpc)
  expect(await (0,eval)(nativeExpression({kind:'probe'}))).toEqual({ready:true})
  expect(await (0,eval)(nativeExpression({kind:'read',threadId:'thread'}))).toMatchObject({id:'thread',ready:true,owner:true,active:false,turns:[{id:'turn'}]})
  expect(disposed).toHaveBeenCalledOnce();expect(roleDisposed).toHaveBeenCalledOnce()
  expect(cell.get).not.toHaveBeenCalled();expect(rpc.startTurn).not.toHaveBeenCalled();expect(rpc.interruptConversation).not.toHaveBeenCalled()
 })
 it('keeps receipts for bound Workflow tools through the export cutoff', async()=>{
  const start = Date.parse('2026-11-26T00:00:00Z')
  const rpc = Object.assign(()=>{}, {
   getHostId: vi.fn().mockResolvedValue('local'),
   getConversation: vi.fn().mockResolvedValue({ id: 'thread', turnHistory: {
    islands: [{ entries: [{ value: 't' }] }], entitiesByKey: {
    t: { id: 'turn', status: 'inProgress', turnStartedAtMs: start, itemTimingsById: {
     command: { startedAtMs: start + 100, completedAtMs: start + 1000 },
    }, items: [
     { id: 'settle', type: 'mcpToolCall', server: 'lazymind', tool: 'workflow.step.complete', status: 'completed',
       arguments: { session_id: 'run', execution_id: 'attempt', secret: 'PRIVATE_ARGUMENT' } },
     { type: 'mcpToolCall', server: 'lazymind', tool: 'other_run', status: 'completed',
       arguments: { session_id: 'other', execution_id: 'unrelated' } },
     { id: 'command', type: 'commandExecution', status: 'completed', command: 'PRIVATE_ARGUMENT' },
     { type: 'dynamicToolCall', tool: 'after_workflow', startedAtMs: start + 501, completedAtMs: start + 550, status: 'completed' },
    ] },
   } } }),
   getStreamRole: vi.fn().mockRejectedValue(Error('No live stream for this conversation')),
  })
  rpcFixture(rpc)
  const result = await (0,eval)(nativeExpression({ kind: 'logs', threadId: 'thread', run_id: 'run', cutoff_ms: start + 500 }))
  expect(rpc.getStreamRole).not.toHaveBeenCalled()
  expect(result.turns).toEqual([])
  expect(result.logs).toContainEqual({
   time: new Date(start + 100).toISOString(), event: 'tool.call', tool: 'commandExecution', status: 'running',
   turn_id: 'turn', item_id: 'command',
  })
  expect(result.logs).toContainEqual(expect.objectContaining({
   tool: 'workflow.step.complete', turn_id: 'turn', item_id: 'settle', attempt_id: 'attempt',
  }))
  expect(JSON.stringify(result)).not.toContain('PRIVATE_')
  const later = await (0,eval)(nativeExpression({ kind: 'logs', threadId: 'thread', run_id: 'run',
   started_ms: start, cutoff_ms: start + 500, results_cutoff_ms: start + 1000 }))
  expect(later.logs).toContainEqual({ time: new Date(start + 1000).toISOString(),
   event: 'tool.result', tool: 'commandExecution', status: 'completed', duration_ms: 900, turn_id: 'turn', item_id: 'command' })
  expect(later.logs.map((row: any) => row.tool)).not.toContain('after_workflow')
  expect(later.logs.map((row: any) => row.tool)).not.toContain('other_run')
 })
 it('does not confuse a config-only RPC with the manager connection or retain a broken RPC',async()=>{
  const rpc=Object.assign(()=>{}, {getHostId:vi.fn().mockResolvedValue('local')})
  const {state,cell}=rpcFixture(rpc)
  cell.store.get=()=>state.client as any
  expect(await codexOperation({kind:'probe'})).toEqual({ready:false})
  expect(rpc.getHostId).not.toHaveBeenCalled()
  delete (globalThis as any).__lazymindCodexDiscovery
  cell.store.get=()=>state
  expect(await codexOperation({kind:'probe'})).toEqual({ready:true})
  rpc.getHostId.mockRejectedValue(Error('RPC closed'))
  expect(await codexOperation({kind:'probe'})).toEqual({ready:false})
  expect((globalThis as any).__lazymindCodexManager).toBeUndefined()
 })
 it('loads earlier Codex history for a run outside the restored window', async () => {
  const time = Date.now()
  const items = [{ type: 'userMessage', text: 'request', startedAtMs: time - 10 },
   { type: 'mcpToolCall', server: 'lazymind', tool: 'workflow.start', status: 'completed',
     result: { structuredContent: { session_id: 'run' } } }]
  const history = { isComplete: false, islands: [{ entries: [{ value: 'turn' }] }],
   entitiesByKey: { turn: { id: 'turn', items: items.slice(1) } } }
  const load = vi.fn(async () => { history.entitiesByKey.turn.items = items; history.isComplete = true })
  rpcFixture(Object.assign(() => {}, { getHostId: async () => 'local', loadOlderConversationTurnsPage: load,
   getConversation: async () => ({ id: 'chat', turnHistory: history }) }))
  const result = await (0,eval)(nativeExpression({ kind: 'logs', threadId: 'chat', run_id: 'run',
   started_ms: time, cutoff_ms: time + 10, include_conversation: true }))
  expect(load).toHaveBeenCalledWith('chat')
  expect(result.logs).toContainEqual(expect.objectContaining({ event: 'conversation.user', text: 'request' }))
 })
 it('exports a restored prompt and the final answer through the snapshot only', async () => {
  const time = Date.parse('2026-12-30T00:00:00Z')
  rpcFixture(Object.assign(() => {}, {
   getHostId: async () => 'local',
   getConversation: async () => ({ id: 'chat', turns: [{
    id: 'turn', status: 'completed', startedAtMs: time, finishedAtMs: time + 900,
    params: { input: [{ type: 'text', text: 'prompt' }] }, items: [
     { type: 'mcpToolCall', server: 'lazymind', tool: 'workflow.step.complete', status: 'completed',
       arguments: { session_id: 'run', execution_id: 'step' }, startedAtMs: time + 400 },
     { type: 'mcpToolCall', server: 'lazymind', tool: 'workflow.state', arguments: { session_id: 'run' } },
     { type: 'mcpToolCall', server: 'lazymind', tool: 'workflow.artifact.get' },
     { type: 'agentMessage', text: 'final', phase: 'final_answer' },
    ],
   }] }),
  }))
  const dialogue = async (cutoff: number, include = true) => {
   const result = await (0,eval)(nativeExpression({ kind: 'logs', threadId: 'chat', run_id: 'run',
    started_ms: time + 100, cutoff_ms: time + 500, results_cutoff_ms: time + cutoff, include_conversation: include }))
   return result.logs.map((row: { text?: string }) => row.text).filter(Boolean)
  }
  expect(await dialogue(1000)).toEqual(['prompt', 'final'])
  expect(await dialogue(800)).toEqual(['prompt'])
  expect(await dialogue(1000, false)).toEqual([])
 })
 it('scopes dialogue and failure text to their Workflow input segment', async () => {
  const time = Date.parse('2026-11-26T00:00:00Z')
  const rpc = Object.assign(() => {}, {
   getHostId: async () => 'local',
   getConversation: async () => ({ id: 'chat', turns: [{
    id: 'mixed', status: 'completed', startedAtMs: time, finishedAtMs: time + 500, items: [
     { id: 'other', type: 'userMessage', content: [{ type: 'text', text: 'unrelated prompt' }] },
     { id: 'other-failure', type: 'dynamicToolCall', tool: 'old_task', error: 'unrelated error', startedAtMs: time + 50, completedAtMs: time + 70 },
     { id: 'steered', type: 'steeringUserMessage', startedAtMs: time + 390, input: [{ type: 'text', text: 'start workflow' }] },
     { type: 'mcpToolCall', server: 'lazymind', tool: 'workflow.start', status: 'completed', result: { structuredContent: { session_id: 'run' } } },
     { id: 'run-failure', type: 'dynamicToolCall', tool: 'run_task', error: { message: 'run error', stack: 's'.repeat(8200) },
       startedAtMs: time + 410, completedAtMs: time + 450 },
     { type: 'mcpToolCall', server: 'lazymind', tool: 'workflow.tool.call', arguments: { session_id: 'run' },
       result: { isError: true, content: [{ type: 'text', text: JSON.stringify({ error: { message: 'render failed', stack_trace: 'at render' } }) }] } },
     { type: 'mcpToolCall', server: 'lazymind', tool: 'workflow.tool.call', arguments: { session_id: 'run' },
       result: { structuredContent: { ok: false, value: 'image failed', error_stack: 'at image' } } },
     { id: 'answer', type: 'agentMessage', content: [{ type: 'Text', text: 'run answer' }] },
     { id: 'late-untimed', type: 'steered', text: 'appended after cutoff without a host timestamp' },
     { type: 'mcpToolCall', server: 'lazymind', tool: 'workflow.step.complete', status: 'completed',
       arguments: { session_id: 'run' }, startedAtMs: time + 800, result: { structuredContent: { session_id: 'run' } } },
    ],
   }] }),
  })
  rpcFixture(rpc)
  const input = { kind: 'logs', threadId: 'chat', run_id: 'run', started_ms: time + 400, cutoff_ms: time + 600 }
  const optedIn = await (0,eval)(nativeExpression({ ...input, include_conversation: true }))
  expect(optedIn.logs).toContainEqual(expect.objectContaining({ event: 'conversation.user', text: 'start workflow' }))
  expect(optedIn.logs).toContainEqual(expect.objectContaining({ event: 'conversation.assistant', text: 'run answer' }))
  expect(optedIn.logs).toContainEqual(expect.objectContaining({ error_detail: 'run error', truncated_fields: ['error_stack'] }))
  expect(optedIn.logs).toContainEqual(expect.objectContaining({ error_detail: 'render failed', error_stack: 'at render' }))
  expect(optedIn.logs).toContainEqual(expect.objectContaining({ status: 'failed', error_detail: 'image failed', error_stack: 'at image' }))
  expect(JSON.stringify(optedIn.logs)).not.toContain('unrelated')
  expect(JSON.stringify(optedIn.logs)).not.toContain('appended after cutoff')
  expect(optedIn.logs).toContainEqual(expect.objectContaining({ event: 'conversation.untimed', omitted_count: 1 }))
  const regular = await (0,eval)(nativeExpression(input))
  expect(regular.logs.some((row: { event: string }) => row.event.startsWith('conversation.'))).toBe(false)
  expect(JSON.stringify(regular.logs)).not.toContain('unrelated error')
 })
 it('uses the existing RPC admission and waits for native ownership before starting',async()=>{
  let role:any=null
  const disposeResult=vi.fn()
  const rpc=Object.assign(()=>{}, {
   getHostId:vi.fn().mockResolvedValue('local'),
   getConversation:vi.fn().mockResolvedValue({id:'thread',resumeState:'resumed',turns:[]}),
   getStreamRole:vi.fn().mockImplementation(async()=>role),
   startTurn:vi.fn().mockResolvedValue({turnId:'receipt',[Symbol.dispose]:disposeResult}),
   interruptConversation:vi.fn(),
  })
  rpcFixture(rpc)
  const input={kind:'start',threadId:'thread',clientId:'client',message:'continue'}
  expect(await codexOperation(input)).toMatchObject({retryable:true})
  expect(rpc.startTurn).not.toHaveBeenCalled()
  role={role:'owner'}
  expect(await codexOperation(input)).toEqual({accepted:true,turnId:'receipt'})
  expect(rpc.startTurn).toHaveBeenCalledWith('thread',expect.objectContaining({request:expect.objectContaining({clientUserMessageId:'client'}),context:expect.objectContaining({useUserMessageAdmission:false})}))
  expect(disposeResult).toHaveBeenCalledOnce()
 })
 it('does not send RPC interrupts when ownership cannot be checked atomically',async()=>{
  const turn={id:'turn',status:'inProgress',items:[]}
  const rpc=Object.assign(()=>{}, {
   getHostId:vi.fn().mockResolvedValue('local'),
   getConversation:vi.fn().mockResolvedValue({id:'thread',resumeState:'resumed',turns:[turn]}),
   getStreamRole:vi.fn().mockResolvedValueOnce({role:'owner'}).mockResolvedValue({role:'follower'}),
   interruptConversation:vi.fn(),
  })
  rpcFixture(rpc)
  expect(await codexOperation({kind:'interrupt',threadId:'thread',turnId:'turn',expectedOwnership:JSON.stringify({inputs:[]})})).toHaveProperty('rejected')
  expect(rpc.interruptConversation).not.toHaveBeenCalled()
  expect(rpc.getConversation).not.toHaveBeenCalled()
 })
 it('discovers the manager held by a desktop signal client ref',async()=>{
  const manager={getHostId:()=> 'local',getConversation:vi.fn(),startTurn:vi.fn(),interruptConversation:vi.fn()}
  const client={node:{familyBindings:new Map([[{kind:'signal-family'},new Map([['local',{value:{atom:{init:null},store:{get:()=>manager},set:vi.fn()}}]])]])}}
  vi.stubGlobal('__lazymindCodexManager',undefined)
  vi.stubGlobal('__codexRoot',{_internalRoot:{current:{memoizedState:{memoizedState:{current:client}}}}})
  vi.stubGlobal('document',{querySelectorAll:()=>[]})
  vi.stubGlobal('Node',class {})
  expect(await codexOperation({kind:'probe'})).toEqual({ready:true})
  expect(manager.startTurn).not.toHaveBeenCalled()
 })
 it('never evaluates derived cells, including cells that grow the registry when read',async()=>{
  const family=new Map<string,any>(),get=vi.fn(()=>{if(family.size<64)family.set(crypto.randomUUID(),{value:{atom:{},store:{},get}});return {}})
  family.set('local',{value:{atom:{},store:{},get}})
  const accessor=vi.fn(()=>{throw Error('application getter was invoked')})
  const client={node:{familyBindings:new Map([[{kind:'readable-family'},family]])}}
  Object.defineProperty(client,'getHostId',{get:accessor})
  vi.stubGlobal('__codexRoot',{_internalRoot:{current:{memoizedState:{memoizedState:{current:client}}}}})
  vi.stubGlobal('document',{querySelectorAll:()=>[]});vi.stubGlobal('Node',class {})
  expect(await (0,eval)(nativeExpression({kind:'probe'}))).toEqual({ready:false})
  expect(get).not.toHaveBeenCalled();expect(accessor).not.toHaveBeenCalled();expect(family.size).toBe(1)
 })
 it('reads only the primitive local registry slot and never calls cell.get',async()=>{
  const manager={getHostId:()=> 'local',getConversation:vi.fn(),startTurn:vi.fn(),interruptConversation:vi.fn()}
  const forbidden=vi.fn(()=>{throw Error('derived subscription')})
  const cell={atom:{init:null},store:{get:vi.fn(()=>manager)},set:vi.fn(),get:forbidden}
  const client={node:{familyBindings:new Map([
   [{kind:'readable-family'},new Map([['local',{value:{...cell,store:{get:forbidden}}}]])],
   [{kind:'signal-family'},new Map([['remote',{value:{...cell,store:{get:forbidden}}}],['local',{value:cell}]])],
  ])}}
  vi.stubGlobal('__lazymindCodexManager',{oldInterface:true})
  vi.stubGlobal('__codexRoot',{_internalRoot:{current:{memoizedState:{memoizedState:{current:client}}}}})
  vi.stubGlobal('document',{querySelectorAll:()=>[]});vi.stubGlobal('Node',class {})
  expect(await codexOperation({kind:'probe'})).toEqual({ready:true})
  expect(forbidden).not.toHaveBeenCalled();expect(cell.store.get).toHaveBeenCalledOnce();expect(cell.store.get).toHaveBeenCalledWith(cell.atom)
 })
 it('backs off failed discovery and discovers a registry initialized later',async()=>{
  let now=0
  vi.stubGlobal('performance',{now:()=>now})
  const root:any={memoizedState:null},querySelectorAll=vi.fn(()=>[])
  vi.stubGlobal('__codexRoot',{_internalRoot:{current:root}})
  vi.stubGlobal('document',{querySelectorAll});vi.stubGlobal('Node',class {})
  expect(await codexOperation({kind:'probe'})).toEqual({ready:false})
  const manager={getHostId:()=> 'local',getConversation:vi.fn(),startTurn:vi.fn(),interruptConversation:vi.fn()}
  root.memoizedState={memoizedState:{current:{node:{familyBindings:new Map([[{kind:'signal-family'},new Map([['local',{value:{atom:{init:null},store:{get:()=>manager},set:vi.fn()}}]])]])}}}}
  now=4999
  expect(await codexOperation({kind:'probe'})).toEqual({ready:false})
  expect(querySelectorAll).toHaveBeenCalledOnce()
  now=5000
  expect(await codexOperation({kind:'probe'})).toEqual({ready:true})
 })
 it('bounds large React trees even when the clock does not advance',async()=>{
  vi.stubGlobal('performance',{now:()=>0})
  let visited=0
  const fiber=():any=>({memoizedState:null,get child(){visited++;return fiber()}})
  vi.stubGlobal('__codexRoot',{_internalRoot:{current:fiber()}})
  vi.stubGlobal('document',{querySelectorAll:()=>[]});vi.stubGlobal('Node',class {})
  expect(await codexOperation({kind:'probe'})).toEqual({ready:false})
  expect(visited).toBeLessThanOrEqual(8000)
  expect(visited).toBeGreaterThan(0)
 })
 it('selects the main chat when the avatar overlay shares its entry point',()=>{
  const main={type:'page',url:'app://-/index.html',id:'main'}
  const overlay={type:'page',url:'app://-/index.html?initialRoute=%2Favatar-overlay',id:'avatar'}
  expect(selectCodexTarget([overlay,main])).toBe(main)
  expect(()=>selectCodexTarget([overlay])).toThrow()
  expect(()=>selectCodexTarget([main,{...main,id:'another'}])).toThrow()
 })
 it('uses the desktop admission path and accepts its native turnId receipt',async()=>{
  const manager={getHostId:()=> 'local',getStreamRole:()=>({role:'owner'}),isConversationStreaming:()=>true,getConversation:()=>({id:'thread',resumeState:'resumed',turns:[]}),startTurn:vi.fn().mockResolvedValue({turnId:'real-turn'}),interruptConversation:vi.fn()}
  vi.stubGlobal('__lazymindCodexManager',manager)
  expect(await codexOperation({kind:'start',threadId:'thread',clientId:'client',message:'continue'})).toEqual({accepted:true,turnId:'real-turn'})
  expect(manager.startTurn).toHaveBeenCalledWith('thread',expect.objectContaining({request:expect.objectContaining({threadId:'thread',clientUserMessageId:'client'}),context:expect.objectContaining({inheritThreadSettings:true,useUserMessageAdmission:false})}))
 })
 it('does not treat an idle placeholder displayed before native resume as ready',async()=>{
  let resumed=false
  const manager={getHostId:()=> 'local',getStreamRole:()=>resumed?{role:'owner'}:null,isConversationStreaming:()=>resumed,
   getConversation:()=>({id:'thread',resumeState:resumed?'resumed':null,turns:[],threadRuntimeStatus:{type:'idle'}}),startTurn:vi.fn().mockResolvedValue({turnId:'accepted'}),interruptConversation:vi.fn()}
  vi.stubGlobal('__lazymindCodexManager',manager)
  expect(await codexOperation({kind:'read',threadId:'thread'})).toMatchObject({active:false,ready:false})
  expect(await codexOperation({kind:'start',threadId:'thread',clientId:'client',message:'resume'})).toMatchObject({retryable:true})
  expect(manager.startTurn).not.toHaveBeenCalled()
  resumed=true
  expect(await codexOperation({kind:'start',threadId:'thread',clientId:'client',message:'resume'})).toEqual({accepted:true,turnId:'accepted'})
 })
 it('passes the expected turn to the native interrupt method',async()=>{
  const manager={getHostId:()=> 'local',getStreamRole:()=>({role:'owner'}),getConversation:()=>({id:'thread',turns:[{turnId:'target',status:'inProgress',items:[]}]}),startTurn:vi.fn(),interruptConversation:vi.fn().mockResolvedValue('target')}
  vi.stubGlobal('__lazymindCodexManager',manager)
  expect(await codexOperation({kind:'interrupt',threadId:'thread',turnId:'target',expectedOwnership:JSON.stringify({inputs:[]})})).toEqual({interruptedTurnId:'target'})
  expect(manager.interruptConversation).toHaveBeenCalledWith('thread','user-stop','target')
 })
 it.each(['steering', 'other-workflow', 'follower', 'ordinary-tool'])(
  'rechecks ownership in the serialized renderer operation after %s changes',async(change)=>{
   const turn={id:'target',turnId:'target',status:'inProgress',items:[
    {type:'userMessage',id:'original',content:[{type:'text',text:'start workflow'}]},
    {type:'mcpToolCall',id:'start',server:'lazymind',tool:'workflow.start',status:'completed',result:{structuredContent:{session_id:'run-1'}}},
   ] as any[]}
   const input={kind:'interrupt',threadId:'thread',turnId:'target',expectedOwnership:JSON.stringify(workflowTurnEvidence(turn))}
   if(change==='steering')turn.items.push({type:'steeringUserMessage',id:'steer',status:'pending',input:[{type:'text',text:'another task'}]})
   if(change==='other-workflow')turn.items.push({type:'mcpToolCall',id:'start-other',server:'lazymind',tool:'workflow.start',status:'completed',result:{structuredContent:{session_id:'run-2'}}})
   if(change==='ordinary-tool')turn.items.push({type:'commandExecution',id:'shell',status:'inProgress'})
   const manager={getHostId:()=> 'local',getStreamRole:()=>({role:change==='follower'?'follower':'owner'}),
    getConversation:()=>({id:'thread',turnHistory:{kind:'canonical',history:{islands:[{entries:[{value:'target'}]}],entitiesByKey:{target:turn}}}}),
    startTurn:vi.fn(),interruptConversation:vi.fn().mockResolvedValue('target')}
   vi.stubGlobal('__lazymindCodexManager',manager)
   const result=await (0,eval)(nativeExpression(input))
   if(change==='ordinary-tool') {
    expect(result).toEqual({interruptedTurnId:'target'})
    expect(manager.interruptConversation).toHaveBeenCalledOnce()
   } else {
    expect(result.rejected).toContain('ownership changed')
    expect(manager.interruptConversation).not.toHaveBeenCalled()
   }
  })
})
