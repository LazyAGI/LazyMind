import {act, fireEvent, render, screen, waitFor, within} from '@testing-library/react';
import {Link, MemoryRouter, Route, Routes} from 'react-router-dom';
import {afterEach, expect, it, vi} from 'vitest';
import {AxiosError} from 'axios';
import {axiosInstance} from '@/components/request';
import type {Dataset} from '@/api/generated/knowledge-client';
import {useDatasetPermissionStore} from '@/modules/knowledge/store/dataset_permission';
import Detail from './index';
vi.mock('react-pdf', () => ({pdfjs: {GlobalWorkerOptions: {}}, Document: () => null, Page: () => null}));
const surfaces=vi.hoisted(()=>({viewer:{} as Record<string,unknown>,viewerRenders:0,chat:{} as Record<string,unknown>,vocabularyEnabled:false,vocabulary:{} as Record<string,unknown>,vocabularyModal:{} as Record<string,unknown>,learningModal:{} as Record<string,unknown>}));
vi.mock('@/modules/knowledge/components/FileViewer', async () => ({default: (await import('react')).forwardRef((_props:Record<string,unknown>, _ref) => { const props = _props; surfaces.viewer=props;surfaces.viewerRenders++;return <div>{props.pdfHeaderStart as React.ReactNode}{props.pdfHeaderEnd as React.ReactNode}<div data-testid="file-viewer" data-file={String(props.file || "")} data-filename={String(props.fileName || "")}/></div>;})}));
vi.mock('@/modules/knowledge/components/PdfTemporaryChat', async () => ({default: (await import('react')).forwardRef((props:Record<string,unknown>, _ref) => {surfaces.chat=props;return null;})}));
vi.mock('@/runtime/mode', async()=>({...await vi.importActual<any>('@/runtime/mode'),isVocabularyEnabled:()=>surfaces.vocabularyEnabled}));
vi.mock('@/modules/vocabulary/DocumentVocabularyPanel',()=>({default:(props:Record<string,unknown>)=>{surfaces.vocabulary=props;return <div data-testid="document-vocabulary">Document vocabulary</div>;}}));
vi.mock('@/modules/vocabulary/AddVocabularyModal',()=>({default:(props:Record<string,unknown>)=>{surfaces.vocabularyModal=props;return null;}}));
vi.mock('@/modules/learning/AddLearningContentModal',()=>({default:(props:Record<string,unknown>)=>{surfaces.learningModal=props;return null;}}));
const originalAdapter = axiosInstance.defaults.adapter;
afterEach(() => {surfaces.vocabularyEnabled=false;surfaces.viewerRenders=0;sessionStorage.clear();localStorage.removeItem('paper-reader:assistant-width');axiosInstance.defaults.adapter = originalAdapter;useDatasetPermissionStore.getState().clearDataset();vi.unstubAllGlobals();});
it('does not render the legacy document layout while file metadata is unresolved', () => {
  axiosInstance.defaults.adapter = () => new Promise(() => {});
  const {container} = render(<MemoryRouter initialEntries={['/doc/library/paper']}><Routes><Route path="/doc/:knowledgeBaseId/:knowledgeId" element={<Detail/>}/></Routes></MemoryRouter>);
  expect(container.querySelector('.paper-nav-pane')).toBeNull();
  expect(screen.getByRole('status')).toBeVisible();
});

function renderDocument(path = '/doc/library/paper') {
  return render(<MemoryRouter initialEntries={[path]}><Routes><Route path="/doc/:knowledgeBaseId/:knowledgeId" element={<Detail/>}/></Routes></MemoryRouter>);
}

it.each([
  'group_name=block&segement_id=older-passage',
  'segement_id=older-passage',
])('keeps the current prebuilt document readable and explains a missing historical citation (%s)', async (query) => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id: 'library', scene: 'general'} as Dataset);
  const lookedUp = vi.fn();
  axiosInstance.defaults.adapter = config => {
    const path = new URL(config.url || '', window.location.origin).pathname;
    if (path.endsWith('/documents/paper/segments/older-passage')) {
      lookedUp();
      return Promise.reject(new AxiosError('Segment not found', 'ERR_BAD_REQUEST', config, undefined, {
        config, status: 404, statusText: 'Not Found', headers: {}, data: {message: 'segment not found'},
      }));
    }
    if (path.endsWith('/documents/paper')) {
      return Promise.resolve({config, status: 200, statusText: 'OK', headers: {}, data: {
        display_name: 'current.md', file_url: '/static/current.md', prebuilt_source_path: 'paper.md',
      }});
    }
    return new Promise(() => {});
  };
  renderDocument(`/doc/library/paper?${query}&from=chat`);
  expect(await screen.findByTestId('file-viewer')).toHaveAttribute('data-filename', 'current.md');
  await waitFor(() => expect(lookedUp).toHaveBeenCalledOnce());
  expect(await screen.findByText(/无法定位原引用片段|Could not locate the original cited passage/)).toBeVisible();
});

it('keeps a valid citation selected when the previous lookup reports a late 404', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id: 'library', scene: 'general'} as Dataset);
  let rejectOldCitation: (() => void) | undefined;
  axiosInstance.defaults.adapter = config => {
    const path = new URL(config.url || '', window.location.origin).pathname;
    if (path.endsWith('/documents/paper/segments/older-passage')) {
      return new Promise((_resolve, reject) => {
        rejectOldCitation = () => reject(new AxiosError('Segment not found', 'ERR_BAD_REQUEST', config, undefined, {
          config, status: 404, statusText: 'Not Found', headers: {}, data: {message: 'segment not found'},
        }));
      });
    }
    if (path.endsWith('/documents/paper/segments/current-passage')) {
      return Promise.resolve({config, status: 200, statusText: 'OK', headers: {}, data: {segment_id: 'current-passage'}});
    }
    if (path.endsWith('/documents/paper')) {
      return Promise.resolve({config, status: 200, statusText: 'OK', headers: {}, data: {
        display_name: 'current.md', file_url: '/static/current.md', prebuilt_source_path: 'paper.md',
      }});
    }
    return new Promise(() => {});
  };
  render(
    <MemoryRouter initialEntries={['/doc/library/paper?group_name=block&segement_id=older-passage']}>
      <Link to="/doc/library/paper?group_name=block&segement_id=current-passage">Open current citation</Link>
      <Routes><Route path="/doc/:knowledgeBaseId/:knowledgeId" element={<Detail/>}/></Routes>
    </MemoryRouter>,
  );
  await waitFor(() => expect(rejectOldCitation).toBeTypeOf('function'));
  fireEvent.click(screen.getByRole('link', {name: 'Open current citation'}));
  await waitFor(() => expect(surfaces.viewer.segment).toMatchObject({segment_id: 'current-passage'}));
  await act(async () => rejectOldCitation?.());
  expect(screen.queryByText(/无法定位原引用片段|Could not locate the original cited passage/)).not.toBeInTheDocument();
  expect(surfaces.viewer.segment).toMatchObject({segment_id: 'current-passage'});
});

it('switches from the loading surface directly into the PDF workspace', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'academic_papers'} as Dataset);
  const observed: Element[] = [];
  vi.stubGlobal("ResizeObserver", class { observe(element: Element) {observed.push(element);} disconnect() {} unobserve() {} });
  let finish!: () => void;
  axiosInstance.defaults.adapter = config => new Promise(resolve => {
    if (config.url?.endsWith('/documents/paper')) finish = () => resolve({config, status: 200, statusText: 'OK', headers: {}, data: {display_name: 'paper.pdf'}});
  });
  const {container} = renderDocument();
  expect(screen.getByRole('status')).toBeVisible();
  await waitFor(() => expect(finish).toBeTypeOf("function"));
  await act(async () => {finish();});
  await waitFor(() => expect(container.querySelector('.is-paper-document')).not.toBeNull());
  expect(container.querySelector('.paper-nav-pane')).toBeNull();
  expect(observed).toContain(container.querySelector('.knowledge-paper-workspace'));
  expect(surfaces.viewer.pdfIRTarget).toEqual(expect.objectContaining({dataset:'library',document:'paper'}));
  expect(surfaces.chat.paperMode).toBe(true);
  expect(screen.queryByRole('status')).toBeNull();
});

it('routes paper quick explanation to the assistant without a Local learning capability', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'academic_papers'} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'paper.pdf'}})
    : new Promise(()=>{});
  const {container}=renderDocument();
  await waitFor(()=>expect(surfaces.viewer.fileName).toBe('paper.pdf'));
  const actions=surfaces.viewer.learningSelectionActions as Array<{key:string;disabled?:boolean}>;
  expect(actions.find(action=>action.key==='explanation')?.disabled).not.toBe(true);
  act(()=>{(surfaces.viewer.onLearningSelection as (key:string,selection:Record<string,unknown>)=>void)('explanation',{text:'attention',context:'Attention scores query-key pairs.',page:4,bbox:[10,20,30,40]});});
  await waitFor(()=>expect(surfaces.chat.selection).toMatchObject({text:'attention',context:'Attention scores query-key pairs.',page:4,bbox:[10,20,30,40],quickExplain:true,question:expect.any(String)}));
  expect(container.querySelector('.paper-chat-pane.is-collapsed')).toBeNull();
});

it.each(["14", "0", "1.5", "-3", "2e2", "9007199254740993", "3&evidencePage=4"])("issues only a single valid evidence page command for %s", async value => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:"library",scene:"academic_papers"} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith("/documents/paper")
    ? Promise.resolve({config,status:200,statusText:"OK",headers:{},data:{display_name:"paper.pdf"}})
    : new Promise(()=>{});
  renderDocument(`/doc/library/paper?evidencePage=${value}`);
  await screen.findByTestId("file-viewer");
  if (value === "14") {
    await waitFor(() => expect(surfaces.viewer.pdfNavigateToPage).toMatchObject({page:14}));
    const request = surfaces.viewer.pdfNavigateToPage as {onHandled: () => void};
    act(() => request.onHandled());
    act(() => (surfaces.viewer.onPdfViewPositionChange as (position:{page:number;progress:number})=>void)({page:7, progress:0}));
  }
  expect(surfaces.viewer.pdfNavigateToPage).toBeUndefined();
});

it('persists same-page reading progress without rerendering the PDF workspace',async()=>{
 useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'academic_papers'} as Dataset);
 axiosInstance.defaults.adapter=config=>config.url?.endsWith('/documents/paper')
  ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'paper.pdf'}})
  : new Promise(()=>{});
 renderDocument();
 await waitFor(()=>expect(surfaces.viewer.pdfViewPosition).toEqual({page:1,progress:0}));
 act(()=>{(surfaces.viewer.onPdfViewPositionChange as (position:{page:number;progress:number})=>void)({page:1,progress:.21});});
 await act(async()=>{await new Promise(resolve=>setTimeout(resolve,0));});
 const renders=surfaces.viewerRenders;
 act(()=>{(surfaces.viewer.onPdfViewPositionChange as (position:{page:number;progress:number})=>void)({page:1,progress:.42});});
 expect(surfaces.viewerRenders).toBe(renders);
 expect(JSON.parse(sessionStorage.getItem('lazymind:pdf-position:paper')||'null')).toEqual({page:1,progress:.42});
});

it('keeps an ordinary PDF in the document workspace with existing learning and chat actions',async()=>{
  surfaces.chat={};
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'manual.pdf'}})
    : new Promise(()=>{});
  const {container}=renderDocument();
  await waitFor(()=>expect(container.querySelector('.paper-workspace-dock')).not.toBeNull());
  expect(container.querySelector('.is-paper-document')).toBeNull();
  expect(container.querySelector('.is-document-reader')).not.toBeNull();
  expect(container.querySelectorAll('.paper-workspace-dock button')).toHaveLength(3);
  expect(screen.queryByRole('button',{name:/Document details|文档详情/})).toBeNull();
  fireEvent.click(screen.getByRole('button',{name:/Document navigation|文档导航/}));
  expect(screen.queryByRole('tab',{name:/References|参考文献/})).toBeNull();
  expect(screen.getByRole('tab',{name:/Outline|目录/})).toBeVisible();
  fireEvent.click(screen.getByRole('button',{name:/Document navigation|文档导航/}));
  expect(surfaces.viewer.pdfIRTarget).toBeUndefined();
  expect(surfaces.viewer.onImportReferenceSelection).toBeUndefined();
  expect(surfaces.viewer.onAddVocabularySelection).toBeUndefined();
  expect(surfaces.viewer.onPdfTranslateSelection).toBeTypeOf('function');
  expect(surfaces.viewer.onLearningSelection).toBeTypeOf('function');
  expect(container.querySelector('.paper-chat-pane.is-collapsed')).not.toBeNull();
  expect(surfaces.chat.paperMode).toBeUndefined();
  fireEvent.click(screen.getByRole('button',{name:/^Document assistant$|^文档助手$/}));
  await waitFor(()=>expect(surfaces.chat.paperMode).toBe(false));

});

it('keeps non-PDF navigation available after the file type is known', async () => {
  axiosInstance.defaults.adapter = config => config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config, status: 200, statusText: 'OK', headers: {}, data: {display_name: 'notes.txt'}})
    : new Promise(() => {});
  const {container} = renderDocument();
  await waitFor(() => expect(container.querySelector('.paper-workspace-dock')).not.toBeNull());
  fireEvent.click(screen.getByRole('button',{name:/Document navigation|文档导航/}));
  expect(screen.queryByRole('tab',{name:/References|参考文献/})).toBeNull();
  expect(screen.getByRole('tab',{name:/Outline|目录/})).toBeVisible();
  expect(screen.queryByRole('status')).toBeNull();
});

it("identifies the source in the tab and toolbar and restores the tab title on return", async () => {
  const original = document.title;
  const name = "FlashAttention-4_ Algorithm and Kernel Pipelining (2603.05451v1).pdf";
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:"library",scene:"academic_papers"} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith("/documents/paper")
    ? Promise.resolve({config,status:200,statusText:"OK",headers:{},data:{display_name:name}})
    : new Promise(()=>{});
  render(<MemoryRouter initialEntries={["/doc/library/paper?evidencePage=11&title=wrong"]}><Routes>
    <Route path="/doc/:knowledgeBaseId/:knowledgeId" element={<Detail/>}/>
    <Route path="/lib/knowledge/detail/library" element={<div>Library overview</div>}/>
  </Routes></MemoryRouter>);
  const toolbar = (await screen.findByTestId("file-viewer")).parentElement!;
  expect(document.title).toBe(name + " · LazyMind");
  expect(within(toolbar).getByTitle(name)).toHaveTextContent(name);
  fireEvent.click(within(toolbar).getByRole("button", {name:/^Paper collection$|^论文集$/}));
  expect(await screen.findByText("Library overview")).toBeVisible();
  expect(document.title).toBe(original);
  expect(screen.queryByTitle(name)).toBeNull();
});

it('does not show the previous document while the next document metadata loads', async () => {
  const original = document.title;
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'first.pdf'}})
    : new Promise(()=>{});
  render(<MemoryRouter initialEntries={['/doc/library/paper']}><Link to="/doc/library/next">Next document</Link><Routes><Route path="/doc/:knowledgeBaseId/:knowledgeId" element={<Detail/>}/></Routes></MemoryRouter>);
  await waitFor(()=>expect(surfaces.viewer.fileName).toBe('first.pdf'));
  expect(document.title).toBe('first.pdf · LazyMind');
  fireEvent.click(screen.getByRole('link',{name:'Next document'}));
  expect(document.title).toBe(original);
  expect(screen.getByRole('status')).toBeVisible();
  expect(screen.queryAllByText('first.pdf')).toHaveLength(0);
});

it('shows a retryable error instead of the legacy layout if metadata fails', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'academic_papers'} as Dataset);
  let attempt = 0;
  axiosInstance.defaults.adapter = config => {
    if (!config.url?.endsWith('/documents/paper')) return new Promise(() => {});
    if (++attempt === 1) return Promise.reject(new Error('metadata unavailable'));
    return Promise.resolve({config, status: 200, statusText: 'OK', headers: {}, data: {display_name: 'paper.pdf'}});
  };
  const {container} = renderDocument();
  const error = await screen.findByRole('alert');
  expect(container.querySelector('.paper-nav-pane')).toBeNull();
  fireEvent.click(error.querySelector('button')!);
  await waitFor(() => expect(container.querySelector('.is-paper-document')).not.toBeNull());
  expect(screen.queryByRole('alert')).toBeNull();
});

it('does not guess the PDF workspace when the library scene cannot be loaded', async () => {
  axiosInstance.defaults.adapter = config => config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'paper.pdf'}})
    : Promise.reject(new Error('dataset unavailable'));
  const {container}=renderDocument();
  await waitFor(()=>expect(screen.getByRole('alert')).toBeVisible());
  expect(container.querySelector('.knowledge-paper-workspace')).toBeNull();
  expect(screen.getByRole('button',{name:/Retry|重\s*试/})).toBeInTheDocument();
});


it('preserves an ordinary document translation draft when switching panels and reopening', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'manual.pdf'}})
    : new Promise(()=>{});
  renderDocument();
  fireEvent.click(await screen.findByRole('button',{name:/^Document assistant$|^文档助手$/}));
  fireEvent.click(screen.getByRole('button',{name:/^Translation$|^翻译$/}));
  const input=screen.getByRole('textbox',{name:'输入要翻译的文字'});
  fireEvent.change(input,{target:{value:'Keep this unfinished translation'}});
  fireEvent.click(screen.getByRole('button',{name:/^Document assistant$|^文档助手$/}));
  expect(input).not.toBeVisible();
  fireEvent.click(screen.getByRole('button',{name:/^Translation$|^翻译$/}));
  expect(input).toBeVisible();
  expect(input).toHaveValue('Keep this unfinished translation');
  fireEvent.click(screen.getByRole('button',{name:/Collapse document assistant|收起文档助手/}));
  expect(input).not.toBeVisible();
  fireEvent.click(screen.getByRole('button',{name:/^Translation$|^翻译$/}));
  expect(input).toBeVisible();
  expect(input).toHaveValue('Keep this unfinished translation');
});


it.each([false,true])('gates the notes and vocabulary reader tool by the existing feature flag (%s)',async(enabled)=>{
  surfaces.vocabularyEnabled=enabled;
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'academic_papers'} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'paper.pdf'}})
    : new Promise(()=>{});
  const {container}=renderDocument();
  fireEvent.click(await screen.findByRole('button',{name:enabled?/^Notes & vocabulary$|^笔记和生词$/:/^Notes$|^笔记$/}));
  if(enabled){
    expect(await screen.findByTestId('document-vocabulary')).toBeInTheDocument();
    expect(surfaces.vocabulary).toEqual(expect.objectContaining({documentId:'paper',refreshToken:0}));
    act(()=>{(surfaces.vocabularyModal.onAdded as ()=>void)();});
    expect(surfaces.vocabulary).toEqual(expect.objectContaining({documentId:'paper',refreshToken:1}));
    expect(container.querySelector('.paper-workspace-dock button[aria-pressed="true"]')).toHaveAccessibleName(/^Notes & vocabulary$|^笔记和生词$/);
    expect(screen.getByRole('tab',{name:/^Vocabulary$|^生词$/})).toHaveAttribute('aria-selected','true');
    expect(screen.getByTestId('document-vocabulary')).toBeVisible();
    act(()=>{(surfaces.viewer.onPdfNoteHighlightClick as (id:string)=>void)('note-id');});
    expect(screen.getByRole('tab',{name:/^Notes$|^笔记$/})).toHaveAttribute('aria-selected','true');
  }else expect(screen.queryByTestId('document-vocabulary')).not.toBeInTheDocument();
  expect(screen.getByRole('button', {name: '研读结果'})).toBeVisible();
  expect(container.querySelectorAll('.paper-workspace-dock button')).toHaveLength(4);
  expect(screen.queryByRole('button',{name:/Document details|文档详情/})).toBeNull();
});

it('opens the vocabulary panel after collecting a word before the reader details were opened',async()=>{
  surfaces.vocabularyEnabled=true;
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'academic_papers'} as Dataset);
  axiosInstance.defaults.adapter=config=>config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'paper.pdf'}})
    : new Promise(()=>{});
  const {container}=renderDocument();
  await screen.findByRole('button',{name:/^Notes & vocabulary$|^笔记和生词$/});
  expect(screen.queryByTestId('document-vocabulary')).not.toBeInTheDocument();
  expect(surfaces.learningModal.onAdded).toBeUndefined();
  act(()=>{(surfaces.vocabularyModal.onAdded as ()=>void)();});
  expect(await screen.findByRole('tab',{name:/^Vocabulary$|^生词$/})).toHaveAttribute('aria-selected','true');
  expect(screen.getByTestId('document-vocabulary')).toBeVisible();
  expect(surfaces.vocabulary.refreshToken).toBe(1);
  expect(container.querySelector('.paper-workspace-dock button[aria-pressed="true"]')).toHaveAccessibleName(/^Notes & vocabulary$|^笔记和生词$/);
});

it('opens vocabulary from the paper reader with the selected word and source evidence',async()=>{
  surfaces.vocabularyEnabled=true;
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'academic_papers'} as Dataset);
  axiosInstance.defaults.adapter=config=>config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'paper.pdf'}})
    : new Promise(()=>{});
  renderDocument();
  await screen.findByRole('button',{name:/^Notes & vocabulary$|^笔记和生词$/});
  const selection={text:'resilient',context:'A resilient approach improves accuracy.',contextTranslation:'一种有韧性的方法提高了准确性。',page:3};
  act(()=>{(surfaces.viewer.onAddVocabularySelection as (value:typeof selection)=>void)(selection);});
  expect(surfaces.vocabularyModal).toEqual(expect.objectContaining({selection,datasetId:'library',documentId:'paper',context:selection.context}));
  act(()=>{(surfaces.vocabularyModal.onClose as ()=>void)();});
  expect(surfaces.vocabularyModal.selection).toBeNull();
});

it('lets the paper reader choose a word from a phrase while retaining source context',async()=>{
  surfaces.vocabularyEnabled=true;
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'academic_papers'} as Dataset);
  axiosInstance.defaults.adapter=config=>config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'paper.pdf'}})
    : new Promise(()=>{});
  renderDocument();
  await screen.findByRole('button',{name:/^Notes & vocabulary$|^笔记和生词$/});
  const selection={text:'resilient approach',context:'A resilient approach improves accuracy.',page:3};
  act(()=>{(surfaces.viewer.onAddVocabularySelection as (value:typeof selection)=>void)(selection);});
  expect(surfaces.vocabularyModal.selection).toBeNull();
  fireEvent.click(await screen.findByRole('button',{name:'加入生词'}));
  await waitFor(()=>expect(surfaces.vocabularyModal.selection).toEqual({...selection,text:'resilient'}));
  expect(surfaces.vocabularyModal).toEqual(expect.objectContaining({datasetId:'library',documentId:'paper',context:selection.context}));
});

it('opens full-document translation from the sidebar and preserves the selection draft', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  axiosInstance.defaults.adapter=config=>config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'manual.pdf'}})
    : new Promise(()=>{});
  renderDocument();
  fireEvent.click(await screen.findByRole('button',{name:/^Translation$|^翻译$/}));
  const modes=screen.getByRole('group',{name:/^Translation mode$|^翻译模式$/});
  const selectionMode=within(modes).getByRole('button',{name:/划词翻译|Text selection/});
  const documentMode=within(modes).getByRole('button',{name:/全文翻译|Full document/});
  expect(selectionMode).toHaveAttribute('aria-pressed','true');
  fireEvent.change(screen.getByRole('textbox',{name:'输入要翻译的文字'}),{target:{value:'Keep my draft'}});
  fireEvent.click(documentMode);
  expect(documentMode).toHaveAttribute('aria-pressed','true');
  expect(screen.queryByRole('textbox',{name:'输入要翻译的文字'})).toBeNull();
  fireEvent.click(screen.getByRole('button',{name:'开始全文翻译'}));
  expect(await screen.findByRole('dialog',{name:'翻译文档'})).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button',{name:'取 消'}));
  fireEvent.click(selectionMode);
  expect(screen.getByRole('textbox',{name:'输入要翻译的文字'})).toHaveValue('Keep my draft');
});

it('shows document translation progress only inside the full-translation view',async()=>{
 useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
 axiosInstance.defaults.adapter=config=>{
  const data=config.url?.endsWith('/documents/paper')?{display_name:'manual.pdf'}
   :config.url?.endsWith('/pdf-capabilities')?{data:{is_pdf:true,reader_ready:true,pdf_kind:'native_text',translations:[],jobs:[{id:'job',kind:'TRANSLATION_PDF',status:'RUNNING',stage:'TRANSLATING',progress:17}]}}
   :undefined;
  return data?Promise.resolve({config,status:200,statusText:'OK',headers:{},data}):new Promise(()=>{});
 };
 renderDocument();
 await screen.findByRole('button',{name:/^Translation$|^翻译$/});
 await waitFor(()=>expect(screen.queryByText('正在翻译文档')).not.toBeInTheDocument());
 fireEvent.click(screen.getByRole('button',{name:/^Translation$|^翻译$/}));
 expect(screen.queryByText('正在翻译文档')).not.toBeInTheDocument();
 fireEvent.click(screen.getByText('全文翻译'));
 expect(await screen.findByText('正在翻译文档')).toBeVisible();
 fireEvent.click(screen.getByText('划词翻译'));
 expect(screen.queryByText('正在翻译文档')).not.toBeInTheDocument();
});

it('resizes the sidebar to half the workspace and restores widths above 640px', async () => {
  localStorage.setItem('paper-reader:assistant-width','750');
  vi.stubGlobal('ResizeObserver',class { constructor(private callback:ResizeObserverCallback) {} observe(element:Element){this.callback([{contentRect:{width:1600,height:1000},target:element} as ResizeObserverEntry],this as unknown as ResizeObserver);} disconnect(){} unobserve(){} });
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  axiosInstance.defaults.adapter=config=>config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'manual.pdf'}})
    : new Promise(()=>{});
  const {container}=renderDocument();
  fireEvent.click(await screen.findByRole('button',{name:/^Translation$|^翻译$/}));
  const divider=screen.getByRole('separator',{name:/调整助手宽度|Resize assistant/});
  expect(divider).toHaveAttribute('aria-valuenow','750');
  fireEvent.keyDown(divider,{key:'End'});
  expect(divider).toHaveAttribute('aria-valuenow','800');
  expect((container.querySelector('.knowledge-paper-workspace') as HTMLElement).style.getPropertyValue('--paper-assistant-width')).toBe('800px');
  localStorage.removeItem('paper-reader:assistant-width');
});


it('reads a cached full translation in the sidebar while retaining the original document', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  axiosInstance.defaults.adapter=config=> {
    const data=config.url?.endsWith('/documents/paper') ? {display_name:'original.pdf',file_url:'/original.pdf'}
      : config.url?.endsWith('/pdf-capabilities') ? {data:{is_pdf:true,reader_ready:true,pdf_kind:'native_text',jobs:[],translations:[{id:'translated',kind:'TRANSLATION_PDF',cache_key:'cache',filename:'translated.pdf',target_language:'zh',provider_type:'llm',created_at:'2026-11-09T00:00:00Z'}]}}
      : undefined;
    return data ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data}) : new Promise(()=>{});
  };
  const {container}=renderDocument();
  fireEvent.click(await screen.findByRole('button',{name:/^Translation$|^翻译$/}));
  fireEvent.click(screen.getByText('全文翻译'));
  await waitFor(()=>expect(container.querySelector('.knowledge-full-translation-viewer [data-filename="translated.pdf"]')).not.toBeNull());
  expect(container.querySelector('.paper-reader-pane [data-testid="file-viewer"]')?.getAttribute('data-file')).toContain('/original.pdf');
  expect(container.querySelector('.knowledge-full-translation-viewer [data-testid="file-viewer"]')?.getAttribute('data-file')).toContain('/pdf-artifacts/translated:content');
  fireEvent.click(screen.getByRole('button',{name:'半屏阅读'}));
  expect(screen.getByRole('separator')).toHaveAttribute('aria-valuenow','720');
  fireEvent.click(screen.getByText('划词翻译'));
  expect(container.querySelector('.knowledge-full-translation-viewer')).toBeNull();
  fireEvent.click(screen.getByText('全文翻译'));
  expect(container.querySelector('.knowledge-full-translation-viewer [data-filename="translated.pdf"]')).not.toBeNull();
});

it('shows a completed background translation in the sidebar without replacing the source', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  let capabilityReads=0;
  const artifact={id:'completed',kind:'TRANSLATION_PDF',cache_key:'cache',filename:'completed.pdf',target_language:'zh',provider_type:'llm',created_at:'2026-11-09T00:00:00Z'};
  axiosInstance.defaults.adapter=config=> {
    let data:unknown;
    if(config.url?.endsWith('/documents/paper')) data={display_name:'original.pdf',file_url:'/original.pdf'};
    if(config.url?.endsWith('/pdf-capabilities')) {
      const ready=++capabilityReads>1;
      data={data:{is_pdf:true,reader_ready:true,pdf_kind:'native_text',translations:ready?[artifact]:[],jobs:[{id:'job',kind:'TRANSLATION_PDF',status:ready?'READY':'RUNNING',stage:ready?'READY':'TRANSLATING',progress:ready?100:30,artifact_id:ready?'completed':undefined}]}};
    }
    return data ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data}) : new Promise(()=>{});
  };
  const {container}=renderDocument();
  await waitFor(()=>expect(container.querySelector('.knowledge-full-translation-viewer [data-filename="completed.pdf"]')).not.toBeNull(),{timeout:4000});
  expect(container.querySelector('.paper-reader-pane [data-testid="file-viewer"]')?.getAttribute('data-file')).toContain('/original.pdf');
  expect(screen.getByRole('region',{name:'全文翻译'})).toBeVisible();
});


it('shows only the current translation while keeping the main PDF on the original', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  const older={id:'older',kind:'TRANSLATION_PDF',cache_key:'older',filename:'older.pdf',target_language:'zh',provider_type:'llm',created_at:'2026-11-08T00:00:00Z'};
  const newer={...older,id:'newer',filename:'newer.pdf',target_language:'en'};
  axiosInstance.defaults.adapter=config=> {
    const data=config.url?.endsWith('/documents/paper') ? {display_name:'original.pdf',file_url:'/original.pdf'}
      : config.url?.endsWith('/pdf-capabilities') ? {data:{is_pdf:true,reader_ready:true,pdf_kind:'image_only',jobs:[],translations:[older,newer],searchable_artifact:{...older,id:'searchable',kind:'SEARCHABLE_PDF',filename:'searchable.pdf'}}}
      : undefined;
    return data ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data}) : new Promise(()=>{});
  };
  const {container}=renderDocument();
  fireEvent.click(await screen.findByRole('button',{name:/^Translation$|^翻译$/}));
  fireEvent.click(screen.getByText('全文翻译'));
  expect(screen.queryByRole('combobox',{name:'全文翻译版本'})).not.toBeInTheDocument();
  expect(screen.getByRole('button',{name:'下载译本'})).toBeVisible();
  expect(screen.getByRole('button',{name:'加入文献附件'})).toBeVisible();
  expect(container.querySelector('.knowledge-full-translation-viewer [data-filename="newer.pdf"]')).not.toBeNull();
  fireEvent.click(screen.getByRole('button',{name:/^Document actions$|^文档操作$/}));
  expect(screen.queryByText('普通版')).not.toBeInTheDocument();
  expect(screen.queryByText('翻译版')).not.toBeInTheDocument();
  expect(container.querySelector('.paper-reader-pane [data-testid="file-viewer"]')?.getAttribute('data-file')).toContain('/original.pdf');
  expect(screen.queryByRole('combobox',{name:'选择缓存译本'})).not.toBeInTheDocument();
  expect(container.querySelector('.knowledge-full-translation-viewer [data-filename="newer.pdf"]')).not.toBeNull();
});

it('resizes live without freezing content widths or rerendering the workspace', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  axiosInstance.defaults.adapter=config=>config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'manual.pdf'}})
    : new Promise(()=>{});
  const {container}=renderDocument();
  fireEvent.click(await screen.findByRole('button',{name:/^Translation$|^翻译$/}));
  await act(async()=>{});
  const before=surfaces.viewerRenders;
  const write=vi.spyOn(localStorage,'setItem');
  vi.stubGlobal('PointerEvent',MouseEvent);
  const frames=new Map<number,FrameRequestCallback>();let sequence=0;
  vi.stubGlobal('requestAnimationFrame',(callback:FrameRequestCallback)=>{frames.set(++sequence,callback);return sequence;});
  vi.stubGlobal('cancelAnimationFrame',(id:number)=>frames.delete(id));
  const divider=screen.getByRole('separator',{name:/调整助手宽度|Resize assistant/});
  divider.setPointerCapture=vi.fn();
  Object.defineProperty(container.querySelector('.paper-reader-pane'),'clientWidth',{value:900});
  Object.defineProperty(container.querySelector('.paper-chat-pane'),'clientWidth',{value:398});
  fireEvent.pointerDown(divider,{button:0,clientX:600});
  for(const x of [580,550,500])fireEvent.pointerMove(divider,{clientX:x});
  act(()=>{for(const callback of frames.values())callback(0);frames.clear();});
  const workspace=container.querySelector('.knowledge-paper-workspace') as HTMLElement;
  expect(workspace.style.getPropertyValue('--paper-assistant-preview-width')).toBe('500px');
  expect(workspace.style.getPropertyValue('--paper-reader-drag-content-width')).toBe('');
  expect(workspace.style.getPropertyValue('--paper-assistant-drag-content-width')).toBe('');
  expect(workspace).toHaveAttribute('data-pane-resizing','true');
  expect(surfaces.viewerRenders).toBe(before);
  expect(write).not.toHaveBeenCalled();
  fireEvent.pointerUp(divider,{clientX:480});
  expect(workspace.style.getPropertyValue('--paper-assistant-preview-width')).toBe('');
  expect(workspace).not.toHaveAttribute('data-pane-resizing');
  expect(workspace.style.getPropertyValue('--paper-assistant-width')).toBe('520px');
  expect(write).toHaveBeenCalledTimes(1);
  expect(write).toHaveBeenLastCalledWith('paper-reader:assistant-width','520');
  write.mockRestore();
});


it('does not rerender the document viewer on background translation progress ticks', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  let reads=0;
  let finishPoll: (()=>void)|undefined;
  axiosInstance.defaults.adapter=config=> {
    if(config.url?.endsWith('/documents/paper')) return Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'original.pdf',file_url:'/original.pdf'}});
    if(config.url?.endsWith('/pdf-capabilities')) {
      const progress=++reads===1?10:35;
      const response={config,status:200,statusText:'OK',headers:{},data:{data:{is_pdf:true,reader_ready:true,pdf_kind:'native_text',translations:[],jobs:[{id:'progress',kind:'TRANSLATION_PDF',status:'RUNNING',stage:'TRANSLATING',progress}]}}};
      return reads===1?Promise.resolve(response):new Promise(resolve=>{finishPoll=()=>resolve(response);});
    }
    return new Promise(()=>{});
  };
  renderDocument();
  fireEvent.click(await screen.findByRole('button',{name:/^Translation$|^翻译$/}));
  fireEvent.click(screen.getByText('全文翻译'));
  await waitFor(()=>expect(finishPoll).toBeTypeOf('function'),{timeout:3000});
  const renders=surfaces.viewerRenders;
  await act(async()=>{finishPoll!();});
  expect(screen.getByText('35%')).toBeInTheDocument();
  expect(surfaces.viewerRenders).toBe(renders);
});

it('resumes translation polling after cancellation fails and allows retry without duplicate requests',async()=>{
 useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
 let cancellationRequests=0;
 let rejectCancellation: ((reason:Error)=>void)|undefined;
 let progress=10;
 axiosInstance.defaults.adapter=config=>{
  if(config.url?.endsWith('/documents/paper'))return Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'original.pdf',file_url:'/original.pdf'}});
  if(config.url?.includes('/pdf-render-jobs/progress')){
   cancellationRequests++;
   return new Promise((_resolve,reject)=>{rejectCancellation=reject;});
  }
  if(config.url?.endsWith('/pdf-capabilities'))return Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{data:{is_pdf:true,reader_ready:true,pdf_kind:'native_text',translations:[],jobs:[{id:'progress',kind:'TRANSLATION_PDF',status:'RUNNING',stage:'TRANSLATING',progress}]}}});
  return new Promise(()=>{});
 };
 renderDocument();
 fireEvent.click(await screen.findByRole('button',{name:/^Translation$|^翻译$/}));
 fireEvent.click(screen.getByText('全文翻译'));
 const cancel=await screen.findByRole('button',{name:'取消'});
 fireEvent.click(cancel);
 await waitFor(()=>expect(cancellationRequests).toBe(1));
 const renders=surfaces.viewerRenders;
 fireEvent.click(cancel);
 await act(async()=>{await Promise.resolve();});
 expect(cancellationRequests).toBe(1);
 await act(async()=>{rejectCancellation!(new Error('Cancellation service unavailable'));});
 expect(await screen.findByText('Cancellation service unavailable')).toBeInTheDocument();
 progress=47;
 await waitFor(()=>expect(screen.getByText('47%')).toBeInTheDocument(),{timeout:3000});
 expect(surfaces.viewerRenders).toBe(renders);
 fireEvent.click(cancel);
 await waitFor(()=>expect(cancellationRequests).toBe(2));
});

it('provides document identity for unsupported notebook parsed previews without developer mode', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'general'} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'Notebook.ipynb',file_url:'/files/Notebook.ipynb'}})
    : new Promise(()=>{});
  renderDocument();
  await waitFor(()=>expect(surfaces.viewer.fileName).toBe('Notebook.ipynb'));
  expect(surfaces.viewer.parsedFallbackTarget).toEqual({dataset:'library',document:'paper'});
});

it('opens and closes document actions without rerendering the PDF workspace', async () => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:'library',scene:'academic_papers'} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith('/documents/paper')
    ? Promise.resolve({config,status:200,statusText:'OK',headers:{},data:{display_name:'paper.pdf'}})
    : new Promise(() => {});
  renderDocument();
  const trigger = await screen.findByRole('button',{name:/^Document actions$|^文档操作$/});
  await act(async () => {});
  const renders = surfaces.viewerRenders;
  fireEvent.click(trigger);
  expect(await screen.findByText('paper.pdf', {selector: '.paper-document-actions strong'})).toBeInTheDocument();
  expect(screen.queryByRole('button',{name:/Paper information|论文信息|paperTasks.paperInfo/})).not.toBeInTheDocument();
  expect(surfaces.viewerRenders).toBe(renders);
  fireEvent.click(trigger);
  expect(surfaces.viewerRenders).toBe(renders);
});

it("uses the PDF metadata for a renamed ordinary document with no extension",async()=>{
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:"library",scene:"general"} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith("/documents/paper")
    ? Promise.resolve({config,status:200,statusText:"OK",headers:{},data:{
      display_name:"Renamed document", type:"PDF", file_url:"/preview", download_file_url:"/original",
    }}) : new Promise(()=>{});
  renderDocument("/doc/library/paper?evidencePage=9");
  await waitFor(()=>expect(surfaces.viewer.pdfNavigateToPage).toMatchObject({page:9}));
  expect(surfaces.viewer.originalExtension).toBe("pdf");
  expect(surfaces.viewer.file).toMatch(/\/original$/);
  expect(surfaces.viewer.fileName).toBe("Renamed document");
});

it("binds collection search links to the hash of the downloaded PDF, including renamed files", async () => {
  const hash = "c".repeat(64);
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:"library",scene:"academic_papers"} as Dataset);
  axiosInstance.defaults.adapter = config => config.url?.endsWith("/documents/paper")
    ? Promise.resolve({config,status:200,statusText:"OK",headers:{},data:{display_name:"paper",type:"PDF",file_url:"/original"}})
    : new Promise(()=>{});
  renderDocument("/doc/library/paper?evidencePage=3&evidenceSha256="+hash);
  await screen.findByTestId("file-viewer");
  expect(surfaces.viewer.expectedSha256).toBe(hash);
  expect(surfaces.viewer.originalExtension).toBe("pdf");
  act(()=> (surfaces.viewer.onPreviewError as () => void)());
  expect(screen.queryByTestId("file-viewer")).toBeNull();
  expect(screen.getByText(/无法核对检索|Could not verify the original PDF/)).toBeVisible();
});

it.each(["duplicate","invalid","non-pdf"])("rejects a conflicting evidence link (%s)", async reason => {
  useDatasetPermissionStore.getState().setCurrentDataset({dataset_id:"library",scene:"general"} as Dataset);
  axiosInstance.defaults.adapter = config => {
    if (config.url?.endsWith("/documents/paper")) return Promise.resolve({config,status:200,statusText:"OK",headers:{},
      data:{display_name:reason==="non-pdf"?"paper.txt":"paper.pdf",file_url:"/original"}});
    return new Promise(()=>{});
  };
  const hash = reason==="invalid" ? "" : "c".repeat(64);
  const extra = reason==="duplicate" ? "&evidenceSha256="+hash : "";
  renderDocument("/doc/library/paper?evidencePage=3&evidenceSha256="+hash+extra);
  await screen.findByText(/无法核对检索|Could not verify the original PDF|无法核对原件|Cannot verify this original/);
  expect(surfaces.viewerRenders).toBe(0);
});
