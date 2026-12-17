import {act,fireEvent,render as renderView,screen,waitFor,within} from '@testing-library/react';
import {beforeEach,describe,expect,it,vi} from 'vitest';
import {useEffect,type ReactNode} from 'react';
import {createInstance} from 'i18next';
import zhCN from '@/i18n/locales/zh-CN';
import enUS from '@/i18n/locales/en-US';
import type {PdfIRDocument} from '@/modules/knowledge/api/pdfIR';
const returnPositionI18n=createInstance();
const state=vi.hoisted(()=>({externalLinkTarget:undefined as string|undefined,externalLinkRel:undefined as string|undefined,nativeClick:undefined as undefined|((item:{pageNumber:number;dest?:unknown[]})=>void),pageLoads:new Map<number,(width:number,height:number)=>void>(),textLayerReady:new Map<number,(() => void)|undefined>(),document:undefined as unknown,status:'ready',error_code:undefined as string|undefined,error_message:undefined as string|undefined,start:vi.fn(),failLoad:false,deferLoad:false,load:undefined as undefined|(()=>void),pdfFile:undefined as unknown,text:undefined as undefined|((page:number)=>Promise<{items:Array<{str:string}>}>)}));
vi.mock('react-i18next',async original=>({...await original<typeof import('react-i18next')>(),useTranslation:()=>({t:(key:string)=>key==='pdfReader.returnPosition'?returnPositionI18n.t(key):key})}));
vi.mock('react-pdf',()=>({pdfjs:{GlobalWorkerOptions:{}},Document:({children,onLoadSuccess,onLoadError,file,onItemClick,externalLinkTarget,externalLinkRel}:{externalLinkTarget?:string;externalLinkRel?:string;file:unknown;onItemClick?:typeof state.nativeClick;children:ReactNode;onLoadSuccess:(value:unknown)=>void;onLoadError:(error:Error)=>void})=>{state.externalLinkTarget=externalLinkTarget;state.externalLinkRel=externalLinkRel;state.pdfFile=file;state.nativeClick=onItemClick;useEffect(()=>{if(state.failLoad){onLoadError(new Error("Invalid PDF"));return;}state.load=()=>onLoadSuccess({numPages:3,getPage:async(page:number)=>({view:[0,0,600,800],getViewport:()=>({width:600,height:800,convertToViewportPoint:(x:number,y:number)=>[x,800-y]}),getTextContent:()=>state.text?state.text(page):Promise.resolve({items:[{str:page===3?'needle result':'ordinary text'}]})})});if(!state.deferLoad)state.load();},[file]);return <>{children}</>;},Page:({width,pageNumber,onLoadSuccess,devicePixelRatio,renderTextLayer,onRenderTextLayerSuccess}:{width:number;pageNumber:number;onLoadSuccess:(page:unknown)=>void;devicePixelRatio?:number;renderTextLayer?:boolean;onRenderTextLayerSuccess?:()=>void})=> {state.textLayerReady.set(pageNumber,onRenderTextLayerSuccess);state.pageLoads.set(pageNumber,(w,h)=>onLoadSuccess({getViewport:()=>({width:w,height:h,convertToViewportPoint:(x:number,y:number)=>[x,h-y]})}));return <div data-testid="rendered-pdf-page" data-width={width} data-pixel-ratio={devicePixelRatio}>{renderTextLayer&&<span data-testid="pdf-text-layer">Selectable PDF sentence</span>}</div>;}}));
vi.mock('@/modules/knowledge/api/pdfIR',async original=>({...await original<typeof import('@/modules/knowledge/api/pdfIR')>(),usePdfIR:()=>({state,starting:false,start:state.start})}));
vi.mock('./pdfPinStore',async original=>({...await original<typeof import('./pdfPinStore')>(),readPdfPinBoard:vi.fn().mockResolvedValue([]),writePdfPinBoard:vi.fn().mockResolvedValue(true)}));
vi.mock('./PdfVisualStudy',()=>({PdfVisualStudy:({autoExplain}:{autoExplain:boolean})=> <aside aria-label="visual-study" data-auto-explain={String(autoExplain)}/> }));
vi.mock('./PdfFormulaStudy',()=>({PdfFormulaStudy:()=> <aside aria-label="formula-study"/>}));
import RenderPdf from './RenderPdf';
import * as readingApi from '@/modules/knowledge/api/readingPreparation';
import {readPdfPinBoard,writePdfPinBoard} from './pdfPinStore';
import {AUTH_USER_CHANGE_EVENT} from '@/components/auth';
const render = renderView;
const target={dataset:'d',document:'one'};
function document(hash='hash'):PdfIRDocument{return {version:1,projection_version:2,source_sha256:hash,parser:{name:'mineru',model:'vlm'},coordinate_space:'normalized_top_left',pages:[{index:0}],blocks:[{id:'formula',type:'formula',page:0,latex:'x',bbox:[.1,.1,.3,.2]},{id:'table',type:'table',page:0,bbox:[.1,.4,.8,.8],table:{rows:[{cells:[{text:'Value',row_span:1,col_span:1}]}],captions:[],footnotes:[],related_blocks:[]}}]};}
function pageButton(page:number){return screen.getByRole('button',{name:`pdfReader.page ${page} / 3`});}
function expectPage(page:number){expect(pageButton(page)).toBeInTheDocument();}

// jsdom has no scrolling layout; model the browser's synchronous scroll offset
// update so geometry tests exercise the live viewport rather than a no-op stub.
beforeEach(()=>{vi.spyOn(HTMLElement.prototype,'scrollTo').mockImplementation(function(this:HTMLElement,options?:ScrollToOptions|number,y?:number){
 if(typeof options==='number'){this.scrollLeft=options;this.scrollTop=y??0;}
 else {if(options?.top!==undefined)this.scrollTop=options.top;if(options?.left!==undefined)this.scrollLeft=options.left;}
});});

beforeEach(()=>{vi.mocked(readPdfPinBoard).mockClear().mockResolvedValue([]);vi.mocked(writePdfPinBoard).mockClear().mockResolvedValue(true);state.pageLoads.clear();state.textLayerReady.clear();state.failLoad=false;state.text=undefined;state.deferLoad=false;sessionStorage.clear();state.document=document();state.status='ready';state.error_code=undefined;state.error_message=undefined;state.start.mockClear();});
beforeEach(async()=>{await returnPositionI18n.init({lng:'zh-CN',fallbackLng:false,resources:{'zh-CN':{translation:zhCN},'en-US':{translation:enUS}}});});

it('keeps the paper reader on the original document without an overview mode',async()=>{
 const view=render(<RenderPdf fileData="paper.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
 await act(async()=>{});
 expect(screen.queryByRole('tab',{name:'pdfReader.insight'})).toBeNull();
 expect(screen.queryByRole('tablist',{name:'pdfReader.reading'})).toBeNull();
 expect(view.container.querySelector('.pdf-reader-overview-scroll')).toBeNull();
 expect(view.container.querySelector('.pdf-reader-workspace')).toHaveAttribute('data-reader-mode','original');
});

it('does not restore legacy highlights with an unknown account owner',async()=>{
 sessionStorage.setItem('pdf-note-highlights:d:one:hash',JSON.stringify([{id:'old',page:1,color:'blue',rects:[[.1,.2,.3,.23]]}]));
 const view=render(<RenderPdf fileData="legacy.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
 await act(async()=>{});
 expect(view.container.querySelector('[data-pdf-note-highlight]')).toBeNull();
});

it('paints notes restored from the library without depending on browser session storage',async()=>{
 const view=render(<RenderPdf fileData="persisted-note.pdf" pdfIRTarget={target} pdfSourceHash="hash" savedNoteHighlights={[{id:'server-note',page:1,color:'blue',rects:[[.1,.2,.4,.24]]}]}/>);
 await act(async()=>{});
 expect(view.container.querySelector('[data-pdf-note-highlight="blue"]')).not.toBeNull();
});

it('opens the saved note represented by a clicked PDF highlight',async()=>{
 const open=vi.fn();
 render(<RenderPdf fileData="click-note.pdf" pdfIRTarget={target} pdfSourceHash="hash" savedNoteHighlights={[{id:'server-note',page:1,color:'yellow',rects:[[.1,.2,.4,.24]]}]} onNoteHighlightClick={open}/>);
 await act(async()=>{});
 fireEvent.click(screen.getByRole('button',{name:'打开笔记'}));
 expect(open).toHaveBeenCalledWith('server-note');
});

it.each([['zh-CN','返回阅读位置'],['en-US','Return to reading position']])('offers a localized return to the reading position in %s',async(lng,label)=>{
 await returnPositionI18n.changeLanguage(lng);
 const props={fileData:'saved-location.pdf'};
 const view=render(<RenderPdf {...props}/>);
 await act(async()=>{});
 view.rerender(<RenderPdf {...props} pdfNavigateToPosition={{page:2,progress:.35,requestId:1}}/>);
 await waitFor(()=>expectPage(2));
 expect(screen.getByRole('button',{name:label})).toHaveTextContent(label);
});

it('isolates saved and mounted note highlights when the account changes',async()=>{
 const previous=localStorage.getItem('lazymind:user');
 const signIn=(userId:string)=>{localStorage.setItem('lazymind:user',JSON.stringify({userId,token:`token-${userId}`,tenantId:'tenant'}));window.dispatchEvent(new Event(AUTH_USER_CHANGE_EVENT));};
 try {
  signIn('alice');
  const props={fileData:'shared.pdf',pdfIRTarget:target,pdfSourceHash:'hash',onNoteSelection:vi.fn()};
  const view=render(<RenderPdf {...props}/>);
  await act(async()=>{});
  const page=screen.getAllByTestId('rendered-pdf-page')[0];
  const text=window.document.createElement('span');text.textContent='A private annotation';page.append(text);
  const pageElement=page.closest('[data-pdf-page-index]')!;
  vi.spyOn(pageElement,'getBoundingClientRect').mockReturnValue({left:0,top:0,right:600,bottom:800,width:600,height:800,x:0,y:0,toJSON:()=>({})});
  const range=window.document.createRange();range.selectNodeContents(text);
  const rect={left:60,top:160,right:180,bottom:184,width:120,height:24};
  Object.defineProperty(range,'getBoundingClientRect',{value:()=>rect});
  Object.defineProperty(range,'getClientRects',{value:()=>[rect]});
  window.getSelection()?.removeAllRanges();window.getSelection()?.addRange(range);
  fireEvent.mouseUp(text);
  fireEvent.click(screen.getByRole('button',{name:'高亮并记笔记'}));
  expect(view.container.querySelector('[data-pdf-note-highlight]')).not.toBeNull();
  act(()=>signIn('bob'));
  expect(view.container.querySelector('[data-pdf-note-highlight]')).toBeNull();
  view.unmount();
  const reopened=render(<RenderPdf {...props}/>);
  await act(async()=>{});
  expect(reopened.container.querySelector('[data-pdf-note-highlight]')).toBeNull();
  act(()=>signIn('alice'));
  expect(reopened.container.querySelector('[data-pdf-note-highlight]')).not.toBeNull();
  reopened.unmount();
 } finally {
  if(previous===null)localStorage.removeItem('lazymind:user');else localStorage.setItem('lazymind:user',previous);
  window.dispatchEvent(new Event(AUTH_USER_CHANGE_EVENT));
  window.getSelection()?.removeAllRanges();
 }
});

describe('reader study integration',()=>{
 it('keeps saved formulas visible without a separate parser menu',async()=>{
  state.status='queued';state.error_code='reading_quota_exhausted';state.error_message='PDF 解析额度已用尽';
  const view=render(<RenderPdf fileData="quota.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
  await act(async()=>{});
  expect(view.container.querySelector('.pdf-formula-trigger')).not.toBeNull();
  expect(screen.queryByText('pdfReader.displaySettings')).not.toBeInTheDocument();
  expect(state.start).not.toHaveBeenCalled();
 });
 it('switches between formula and table studies instead of opening two panels',async()=>{
  render(<RenderPdf fileData="test.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
  fireEvent.click(window.document.querySelector('.pdf-formula-trigger')!);
  expect(screen.getByRole('complementary',{name:'formula-study'})).toBeInTheDocument();
  fireEvent.click(window.document.querySelector('.pdf-table-marker')!);
  expect(screen.queryByRole('complementary',{name:'formula-study'})).not.toBeInTheDocument();
  expect(screen.getByRole('complementary',{name:'visual-study'})).toBeInTheDocument();
  fireEvent.click(window.document.querySelector('.pdf-formula-trigger')!);
  expect(screen.queryByRole('complementary',{name:'visual-study'})).not.toBeInTheDocument();
  await act(async()=>{});
 });
 it('closes the table study when the source changes and suppresses mismatched structures',async()=>{
  const view=render(<RenderPdf fileData="test.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
  fireEvent.click(window.document.querySelector('.pdf-table-marker')!);
  state.document=document('next');
  view.rerender(<RenderPdf fileData="next.pdf" pdfIRTarget={target} pdfSourceHash="next"/>);
  expect(screen.queryByRole('complementary',{name:'visual-study'})).not.toBeInTheDocument();
  view.rerender(<RenderPdf fileData="mismatch.pdf" pdfIRTarget={target} pdfSourceHash="different"/>);
  expect(screen.queryByRole('button',{name:'pdfTable.openCatalog'})).not.toBeInTheDocument();
  await act(async()=>{});
 });
});

it('publishes only source-verified IR and returns to original for an external block jump',async()=>{
 const notify=vi.fn();const props={fileData:'test.pdf',pdfIRTarget:target,pdfSourceHash:'hash',onPdfIRDocumentChange:notify};
 const view=render(<RenderPdf {...props}/>);
 expect(notify).toHaveBeenLastCalledWith(state.document);

 expect(screen.getByRole('button',{name:/pdfReader.page/})).toBeInTheDocument();
 view.rerender(<RenderPdf {...props} pdfNavigateTo={{id:'table',requestId:1}}/>);
 await waitFor(()=>expect(screen.getByRole('button',{name:/pdfReader.page/})).toBeInTheDocument());
 expect(view.container.querySelector('.pdf-study-highlight')).toBeInTheDocument();
 view.rerender(<RenderPdf {...props} pdfSourceHash="unverified"/>);
 expect(notify).toHaveBeenLastCalledWith(undefined);
});

it('retains rendered pages and source while resizing, hiding and restoring the reader',async()=>{
 const callbacks:Array<()=>void>=[];
 vi.stubGlobal('ResizeObserver',class{constructor(callback:()=>void){callbacks.push(callback)}observe(){}disconnect(){}});
 const width=vi.spyOn(HTMLElement.prototype,'clientWidth','get').mockReturnValue(800);
 const height=vi.spyOn(HTMLElement.prototype,'clientHeight','get').mockReturnValue(600);
 const view=render(<RenderPdf fileData="test.pdf" pdfIRTarget={target} pdfSourceHash="hash" paperMode/>);
 await waitFor(()=>expect(screen.getAllByTestId('rendered-pdf-page')[0]).toHaveAttribute('data-width','1200'));
 const page=screen.getAllByTestId('rendered-pdf-page')[0];
 const source=state.pdfFile;
 expect(page.closest('[data-pdf-page-index]')).toHaveStyle({width:'780px'});
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.nextPage'}));

 width.mockReturnValue(0);height.mockReturnValue(0);act(()=>callbacks.forEach(callback=>callback()));
 expect(screen.getAllByTestId('rendered-pdf-page')[0]).toHaveAttribute('data-width','1200');
 width.mockReturnValue(600);height.mockReturnValue(500);act(()=>callbacks.forEach(callback=>callback()));
 await waitFor(()=>expect(screen.getAllByTestId('rendered-pdf-page')[0]).toHaveAttribute('data-width','1200'));
 expect(screen.getAllByTestId('rendered-pdf-page')[0]).toBe(page);
 await waitFor(()=>expect(page.closest('[data-pdf-page-index]')).toHaveStyle({width:'580px'}));
 expectPage(2);
 expect(state.pdfFile).toBe(source);
 width.mockReturnValue(390);act(()=>callbacks.forEach(callback=>callback()));
 await waitFor(()=>expect(page.closest('[data-pdf-page-index]')).toHaveStyle({width:'370px'}));
 width.mockReturnValue(1600);act(()=>callbacks.forEach(callback=>callback()));
 await waitFor(()=>expect(page.closest('[data-pdf-page-index]')).toHaveStyle({width:'1152px'}));
 expectPage(2);
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomIn'}));
 expect(page.closest('[data-pdf-page-index]')).toHaveStyle({width:'1267px'});
 expect(screen.getAllByTestId('rendered-pdf-page')[0]).toBe(page);
 view.unmount();width.mockRestore();height.mockRestore();vi.unstubAllGlobals();
});


it('navigates pages and changes zoom without search controls',async()=>{
 const view=render(<RenderPdf fileData="test.pdf" defaultPageWidth={600} paperMode/>);
 await waitFor(()=>expectPage(1));
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.nextPage'}));
 expectPage(2);
 fireEvent.click(pageButton(2));
 const pageInput=screen.getByRole('spinbutton',{name:'pdfReader.page'});
 fireEvent.change(pageInput,{target:{value:'99'}});
 fireEvent.keyDown(pageInput,{key:'Enter'});
 expectPage(3);
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.previousPage'}));
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomIn'}));
 await waitFor(()=>expect(screen.getAllByTestId('rendered-pdf-page')[0]).toHaveAttribute('data-width','1200'));
 expect(screen.getAllByTestId('rendered-pdf-page')[0].closest('[data-pdf-page-index]')).toHaveStyle({width:'792px'});
 expectPage(2);
 expect(screen.queryByRole('searchbox')).toBeNull();
 view.unmount();
});

it('renders paper PDFs slightly larger than source size while the toolbar reads 100%',()=>{
 const view=render(<RenderPdf fileData="base-scale.pdf" defaultPageWidth={600} paperMode/>);
 const page=view.container.querySelector('[data-pdf-page-index]');
 expect(screen.getByRole('button',{name:'100%'})).toBeInTheDocument();
 expect(page).toHaveStyle({width:'720px'});
 expect(Number(screen.getAllByTestId('rendered-pdf-page')[0].dataset.pixelRatio)).toBeGreaterThanOrEqual(1.5);
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomIn'}));
 expect(screen.getByRole('button',{name:'110%'})).toBeInTheDocument();
 expect(page).toHaveStyle({width:'792px'});
 fireEvent.click(screen.getByRole('button',{name:'110%'}));
 const zoomInput=screen.getByRole('spinbutton',{name:'pdfReader.zoomPercent'});
 fireEvent.change(zoomInput,{target:{value:'100'}});
 fireEvent.keyDown(zoomInput,{key:'Enter'});
 expect(screen.getByRole('button',{name:'100%'})).toBeInTheDocument();
 expect(page).toHaveStyle({width:'720px'});
});

it('fits the paper page inside the reading pane at default zoom when an assistant is open',()=>{
 const callbacks:Array<()=>void>=[];
 vi.stubGlobal('ResizeObserver',class{constructor(callback:()=>void){callbacks.push(callback)}observe(){}disconnect(){}});
 const width=vi.spyOn(HTMLElement.prototype,'clientWidth','get').mockReturnValue(600);
 const height=vi.spyOn(HTMLElement.prototype,'clientHeight','get').mockReturnValue(500);
 const view=render(<RenderPdf fileData="sidebar.pdf" defaultPageWidth={600} paperMode/>);
 act(()=>callbacks.forEach(callback=>callback()));
 expect(view.container.querySelector('[data-pdf-page-index]')).toHaveStyle({width:'580px'});
 view.unmount();width.mockRestore();height.mockRestore();vi.unstubAllGlobals();
});

it('fits ordinary documents to their available width at the default zoom',()=>{
 const view=render(<RenderPdf fileData="ordinary.pdf" defaultPageWidth={600}/>);
 const page=view.container.querySelector('[data-pdf-page-index]');
 expect(screen.getByRole('button',{name:'100%'})).toBeInTheDocument();
 expect(page).toHaveStyle({width:'600px'});
 expect(screen.getByRole('navigation',{name:'paperShell.document'})).toBeInTheDocument();
});

it('keeps page navigation in the toolbar without covering each PDF page with a page badge',()=>{
 const view=render(<RenderPdf fileData="page-badge.pdf" defaultPageWidth={600}/>);
 expectPage(1);
 expect(view.container.querySelector('.pdf-reader-page-total')).toHaveTextContent('/ 3');
 expect(view.container.querySelector('[data-pdf-page-index="0"]')).not.toHaveTextContent('1/3');
});

it('pans the PDF viewport with the hand tool and leaves page controls available',async()=>{
 const view=render(<RenderPdf fileData="hand-pan.pdf" defaultPageWidth={600} paperMode/>);
 await waitFor(()=>expect(screen.getByRole('button',{name:'pdfReader.panPaper'})).toBeEnabled());
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.panPaper'}));
 expect(screen.getByRole('button',{name:'pdfReader.panPaper'})).toHaveAttribute('aria-pressed','true');
 const pane=view.container.querySelector<HTMLElement>('.pdf-reader-with-study > div')!;
 pane.scrollLeft=240;
 const before=pane.scrollLeft;
 fireEvent.pointerDown(pane,{button:0,pointerId:1,clientX:150,clientY:150});
 fireEvent.pointerMove(pane,{pointerId:1,clientX:105,clientY:150});
 expect(pane.scrollLeft).toBe(before+45);
 fireEvent.pointerUp(pane,{pointerId:1});
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.panPaper'}));
 expect(screen.getByRole('button',{name:'pdfReader.panPaper'})).toHaveAttribute('aria-pressed','false');
 expectPage(1);
});

it('minimizes a pinned formula and restores it from the six-slot dock',async()=>{
 localStorage.setItem('lazymind:user',JSON.stringify({userId:'pin-test',username:'pin-test',token:'pin-test-token',tenantId:'tenant'}));
 render(<RenderPdf fileData="pinned-formula.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
 await waitFor(()=>expect(screen.getByRole('button',{name:'pdfReader.captureRegion'})).toBeEnabled());
 fireEvent.click(window.document.querySelector('.pdf-formula-trigger')!);
 fireEvent.click(screen.getByRole('button',{name:'钉住研读窗口'}));
 expect(screen.getByRole('dialog',{name:'原文解读'}).parentElement).toHaveClass('is-pinned');
 fireEvent.click(screen.getByRole('button',{name:'最小化研读窗口'}));
 expect(screen.queryByRole('dialog',{name:'原文解读'})).not.toBeInTheDocument();
 fireEvent.click(screen.getByRole('button',{name:/展开已收起内容/}));
 fireEvent.click(screen.getByRole('button',{name:/恢复公式/}));
 expect(screen.getByRole('dialog',{name:'原文解读'}).parentElement).toHaveClass('is-pinned');
 localStorage.removeItem('lazymind:user');
});

it('does not keep writing a stationary pinned study after its geometry is saved',async()=>{
 localStorage.setItem('lazymind:user',JSON.stringify({userId:'pin-idle',username:'pin-idle',token:'pin-idle-token',tenantId:'tenant'}));
 render(<RenderPdf fileData="stationary-pin.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
 await waitFor(()=>expect(screen.getByRole('button',{name:'pdfReader.captureRegion'})).toBeEnabled());
 fireEvent.click(window.document.querySelector('.pdf-formula-trigger')!);
 fireEvent.click(screen.getByRole('button',{name:'钉住研读窗口'}));
 await waitFor(()=>expect(writePdfPinBoard).toHaveBeenCalledTimes(1));
 await act(async()=>{await new Promise(resolve=>setTimeout(resolve,450));});
 expect(writePdfPinBoard).toHaveBeenCalledTimes(1);
 localStorage.removeItem('lazymind:user');
});

it('auto explains a figure when it is first opened from the PDF',async()=>{
 state.document={...document(),blocks:[...document().blocks,{id:'image',type:'image',page:0,bbox:[.1,.2,.3,.4],image:{captions:['Method architecture'],footnotes:[],related_blocks:[]}}]};
 render(<RenderPdf fileData="first-figure.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
 await waitFor(()=>expect(window.document.querySelector('.pdf-figure-layer button')).toBeInTheDocument());
 fireEvent.click(window.document.querySelector('.pdf-figure-layer button')!);
 expect(screen.getByRole('complementary',{name:'visual-study'})).toHaveAttribute('data-auto-explain','true');
});

it('renders custom header actions without a separate reader tools menu',()=>{
 renderView(<RenderPdf fileData="custom-header.pdf" pdfIRTarget={target} pdfSourceHash="hash" pdfHeaderEnd={<button>Document actions</button>}/>);
 expect(screen.getByRole('button',{name:'Document actions'})).toBeVisible();
 expect(screen.queryByRole('button',{name:'阅读工具'})).toBeNull();
});

it('opens formula and table reading in a floating source dialog instead of a reader sidebar',()=>{
 const view=render(<RenderPdf fileData="source-popup.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
 fireEvent.click(view.container.querySelector('.pdf-formula-trigger')!);
 expect(window.document.querySelector('[role="dialog"][aria-label="原文解读"]')).toBeInTheDocument();
 expect(view.container.querySelector('.pdf-reader-with-study > .pdf-formula-study')).toBeNull();
 fireEvent.click(window.document.querySelector('[aria-label="关闭原文解读"]')!);
 fireEvent.click(view.container.querySelector('.pdf-table-marker')!);
 expect(window.document.querySelector('[role="dialog"][aria-label="原文解读"]')).toBeInTheDocument();
 expect(view.container.querySelector('.pdf-reader-with-study > .pdf-table-study')).toBeNull();
});

it('keeps zoom when verified parsing arrives and restores source-scoped reading preferences',async()=>{
 sessionStorage.clear();
 state.document=undefined;
 const props={fileData:"preferences.pdf",pdfIRTarget:target,pdfSourceHash:"preferences"};
 const view=render(<RenderPdf {...props}/>);
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomIn'}));

 state.document=document("preferences");
 view.rerender(<RenderPdf {...props}/>);
 expect(screen.getByRole('button',{name:/pdfReader.page/})).toBeInTheDocument();
 view.unmount();
 render(<RenderPdf {...props}/>);
 expect(screen.getByRole('button',{name:/pdfReader.page/})).toBeInTheDocument();

 expect(screen.getByRole('button',{name:'110%'})).toBeInTheDocument();
 await act(async()=>{});
 sessionStorage.clear();
});


it('omits the PDF download action and still opens the study panel',async()=>{
 const onStudyOpenChange=vi.fn();
 render(<RenderPdf fileData={new ArrayBuffer(12)} pdfIRTarget={target} pdfSourceHash="hash" onStudyOpenChange={onStudyOpenChange}/>);
 expect(screen.queryByRole('button',{name:'pdfReader.download'})).toBeNull();
 fireEvent.click(window.document.querySelector('.pdf-formula-trigger')!);
 expect(onStudyOpenChange).toHaveBeenLastCalledWith(true);
 await act(async()=>{});
});

it('opens an external page request in the original PDF without requiring parsed IR',async()=>{
 state.document=undefined;
 const props={fileData:"page-request.pdf",pdfIRTarget:target};
 const view=render(<RenderPdf {...props}/>);
 await act(async()=>{});

 view.rerender(<RenderPdf {...props} pdfNavigateToPage={{page:2,requestId:1}}/>);
 expect(screen.queryByRole('tablist')).toBeNull();
 expectPage(2);
 await act(async()=>{});
});


it.each([2, 4, -1, 1.5])("resolves page request %s once after load, ahead of saved progress only if in bounds", async page => {
  state.deferLoad = true;
  const onHandled = vi.fn();
  const props = {fileData:"deep-link.pdf", viewPosition:{page:1,progress:.4}, pdfNavigateToPage:{page,requestId:1,onHandled}};
  const view = render(<RenderPdf {...props}/>);
  await act(async()=>{});
  expect(onHandled).not.toHaveBeenCalled();
  await act(async () => { state.load?.(); });
  expectPage(page === 2 ? 2 : 1);
  fireEvent.click(screen.getByRole("button",{name:"pdfReader.nextPage"}));
  view.rerender(<RenderPdf {...props} defaultPageWidth={480} pdfNavigateToPage={{...props.pdfNavigateToPage}}/>);
  expectPage(page === 2 ? 3 : 2);
  expect(onHandled).toHaveBeenCalledTimes(1);
  if (page === 4) expect(await screen.findByText(/Page 4 is unavailable|无法跳转到第 4 页/)).toBeVisible();
  await act(async () => {});
});

it('keeps transferable PDF bytes for downloading and blocks navigation until the new source loads',async()=>{
 const file=new ArrayBuffer(16);
 const view=render(<RenderPdf fileData={file}/>);
 await act(async()=>{});
 expect(state.pdfFile).not.toBe(file);
 structuredClone(state.pdfFile,{transfer:[state.pdfFile as ArrayBuffer]});
 expect(file.byteLength).toBe(16);
 state.deferLoad=true;
 view.rerender(<RenderPdf fileData="pending.pdf" pdfNavigateToPage={{page:3,requestId:1}}/>);
 expect(screen.getByRole('button',{name:'pdfReader.nextPage'})).toBeDisabled();
 act(()=>state.load?.());
 expectPage(3);
 await act(async()=>{});
});

it('preserves the current page on zoom despite an unchanged controlled position',async()=>{
 const view=render(<RenderPdf fileData="controlled.pdf" defaultPageWidth={600} viewPosition={{page:1,progress:0}}/>);
 await act(async()=>{});
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.nextPage'}));
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomIn'}));
 expectPage(2);
 view.rerender(<RenderPdf fileData="controlled.pdf" defaultPageWidth={480} viewPosition={{page:1,progress:0}}/>);
 expectPage(2);
});

it('ignores removed legacy reader modes for an ordinary PDF',async()=>{
 sessionStorage.setItem('pdf-reader:::plain',JSON.stringify({mode:'insight',zoom:1}));
 render(<RenderPdf fileData="plain.pdf" pdfSourceHash="plain"/>);
 expect(screen.getByRole('button',{name:/pdfReader.page/})).toBeInTheDocument();
 expect(screen.queryByRole('tablist')).toBeNull();
 await act(async()=>{});
});


it('keeps PDF reading visible when source hashing replaces the loaded buffer',async()=>{
 state.document=undefined;
 const view=render(<RenderPdf fileData={new ArrayBuffer(4)} pdfIRTarget={target}/>);

 view.rerender(<RenderPdf fileData={new ArrayBuffer(4)} pdfIRTarget={target} pdfSourceHash="newly-hashed"/>);
 expect(screen.getByRole('button',{name:/pdfReader.page/})).toBeInTheDocument();
 await act(async()=>{});
});

 it('retains header slots without legacy reader modes',async()=>{
 sessionStorage.setItem('pdf-reader:d:one:hash',JSON.stringify({mode:'insight',zoom:1}));
 const view=render(<RenderPdf fileData="test.pdf" pdfIRTarget={target} pdfSourceHash="hash" pdfHeaderStart={<button>Library</button>} pdfHeaderEnd={<button>Workspace</button>}/>);
 expect(screen.queryByRole('tablist')).toBeNull();
 expect(screen.queryByRole('button',{name:'pdfReader.bilingual'})).toBeNull();
 expect(view.container.querySelector('.pdf-bilingual-reader')).toBeNull();
 expect(view.container.querySelector('.pdf-reader-header-start')).toContainElement(screen.getByRole('button',{name:'Library'}));
 await act(async()=>{});
 });

it('keeps the library action available when PDF decoding fails',async()=>{
 state.failLoad=true;const back=vi.fn();
 render(<RenderPdf fileData="broken.pdf" pdfHeaderStart={<button onClick={back}>Library</button>} pdfHeaderEnd={<button>Assistant</button>}/>);
 expect(await screen.findByText(/Invalid PDF/)).toBeInTheDocument();
 expect(screen.getAllByRole('button',{name:'Library'})).toHaveLength(1);
 fireEvent.click(screen.getByRole('button',{name:'Library'}));expect(back).toHaveBeenCalledOnce();
 expect(screen.getByRole('button',{name:'Assistant'})).toBeInTheDocument();
});

it('keeps the captured quote while typing, never offers reference import, and uses white pages at zoom',async()=>{
 const ask=vi.fn(),importReference=vi.fn();
 const view=render(<RenderPdf fileData="selection.pdf" onAskSelection={ask} onImportReferenceSelection={importReference} gapBackground="#777" referenceActions={[{referenceId:'ref',rawText:'Source quote',kind:'download',page:1,bbox:[0,0,600,800]}]}/>);
 await act(async()=>{});
 const page=screen.getAllByTestId('rendered-pdf-page')[0];
 const text=window.document.createElement('span');text.textContent='Source quote';text.dataset.referenceId='ref';page.append(text);
 const range=window.document.createRange();range.selectNodeContents(text);
 Object.defineProperty(range,'getBoundingClientRect',{value:()=>({left:100,top:200,right:200,bottom:220,width:100,height:20})});
 Object.defineProperty(range,'getClientRects',{value:()=>[]});
 window.getSelection()?.removeAllRanges();window.getSelection()?.addRange(range);
 fireEvent.mouseUp(text);
 const input=screen.getByRole('textbox',{name:'向 AI 提问或记笔记'});
 input.focus();fireEvent.change(input,{target:{value:'Explain this result'}});
 window.getSelection()?.removeAllRanges();window.document.dispatchEvent(new Event('selectionchange'));
 fireEvent.mouseUp(input);
 expect(input).toHaveValue('Explain this result');
 expect(screen.queryByText('下载并加入知识库')).toBeNull();
 fireEvent.click(screen.getByRole('button',{name:'向 AI 提问'}));
 expect(ask).toHaveBeenCalledWith(expect.objectContaining({text:'Source quote',question:'Explain this result',page:1}));
 expect(importReference).not.toHaveBeenCalled();
 expect(screen.queryByRole('dialog',{name:'选中文本操作'})).toBeNull();
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomOut'}));
 expect(page.closest('[data-pdf-page-index]')).toHaveStyle({background:'#ffffff',boxShadow:'none'});
 expect(view.container.querySelector('.pdf-reader-with-study')?.firstElementChild).toHaveStyle({backgroundColor:'#ffffff'});
});

it('keeps page and zoom controls in the header without search or download',async()=>{
 const view=renderView(<RenderPdf fileData="tools.pdf" pdfIRTarget={target} pdfSourceHash="hash" pdfHeaderStart={<button>Library</button>} pdfHeaderEnd={<button>Document actions</button>}/>);
 const header=view.container.querySelector('.pdf-reader-header');
 expect(header).toContainElement(pageButton(1));
 expect(header).toContainElement(screen.getByRole('button',{name:'pdfReader.zoomIn'}));
 expect(screen.queryByRole('searchbox')).toBeNull();
 expect(screen.queryByRole('button',{name:'pdfReader.download'})).toBeNull();
 expect(view.container.querySelector('.pdf-reader-workspace > .pdf-reader-toolbar')).toBeNull();
 await act(async()=>{});
});
it('sends reading progress to the outer page after scrolling settles',async()=>{
 const onViewPositionChange=vi.fn();
 const view=render(<RenderPdf fileData="progress.pdf" onViewPositionChange={onViewPositionChange}/>);
 const viewport=view.container.querySelector('.pdf-reader-with-study')!.firstElementChild as HTMLElement;
 await act(async()=>{});
 viewport.scrollTop=80;fireEvent.scroll(viewport);
 viewport.scrollTop=120;fireEvent.scroll(viewport);
 expect(onViewPositionChange).not.toHaveBeenCalled();
 await waitFor(()=>expect(onViewPositionChange).toHaveBeenCalledTimes(1));
 expect(onViewPositionChange).toHaveBeenCalledWith(expect.objectContaining({page:1,progress:expect.any(Number)}));
 view.unmount();
});
it('preserves the reading anchor when a newly mounted page reveals a different height',async()=>{
 const width=vi.spyOn(HTMLElement.prototype,'clientWidth','get').mockReturnValue(800);
 const height=vi.spyOn(HTMLElement.prototype,'clientHeight','get').mockReturnValue(600);
 const view=render(<RenderPdf fileData="mixed-pages.pdf" defaultPageWidth={600} paperMode/>);await act(async()=>{});
 fireEvent.click(pageButton(1));
 fireEvent.change(screen.getByRole('spinbutton',{name:'pdfReader.page'}),{target:{value:'3'}});
 fireEvent.keyDown(screen.getByRole('spinbutton',{name:'pdfReader.page'}),{key:'Enter'});
 const viewport=view.container.querySelector('.pdf-reader-with-study')!.firstElementChild as HTMLElement;
 const scroll=vi.spyOn(viewport,'scrollTo');scroll.mockClear();
 act(()=>state.pageLoads.get(2)!(600,1000));
 expectPage(3);
 expect(scroll).toHaveBeenLastCalledWith({top:2200,behavior:'auto'});
 view.unmount();width.mockRestore();height.mockRestore();
});


it('closes a table study without navigating away from the reading position',async()=>{
 const view=render(<RenderPdf fileData="return.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
 fireEvent.click(window.document.querySelector('.pdf-table-marker')!);
 expect(screen.getByRole('dialog')).toBeInTheDocument();
 expect(screen.queryByRole('button',{name:'pdfFormula.returnReading'})).toBeNull();
 fireEvent.click(screen.getByRole('button',{name:'关闭原文解读'}));
 expect(screen.queryByRole('dialog')).toBeNull();
 view.unmount();
 await act(async()=>{});
});

it('scales zoom monotonically around the fitted reading baseline',async()=>{
 const width=vi.spyOn(HTMLElement.prototype,'clientWidth','get').mockReturnValue(800);
 const height=vi.spyOn(HTMLElement.prototype,'clientHeight','get').mockReturnValue(600);
 const view=render(<RenderPdf fileData="zoom-fit.pdf" paperMode/>);
 const page=view.container.querySelector('[data-pdf-page-index]');
 expect(page).toHaveStyle({width:'780px'});
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomOut'}));
 expect(page).toHaveStyle({width:'702px'});
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomIn'}));
 expect(page).toHaveStyle({width:'780px'});
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomIn'}));
 expect(page).toHaveStyle({width:'858px'});
 view.unmount();width.mockRestore();height.mockRestore();
 await act(async()=>{});
});

it('follows native PDF destinations without requiring a rendered target or parsed document',async()=>{
 state.document=undefined;
 const position=vi.fn();
 render(<RenderPdf fileData="native-links.pdf" onViewPositionChange={position}/>);
 await act(async()=>{});
 expect(state.nativeClick).toBeTypeOf('function');
 await act(async()=>{state.nativeClick?.({pageNumber:3,dest:[2,{name:'XYZ'},0,400,null]});});
 await waitFor(()=>expectPage(3));
 expect(position).toHaveBeenLastCalledWith({page:3,progress:.5});
});

it('keeps native link navigation working through the callback retained by react-pdf after a source change',async()=>{
 const position=vi.fn();
 const view=render(<RenderPdf fileData="first.pdf" onViewPositionChange={position}/>);
 const retainedClick=state.nativeClick;
 view.rerender(<RenderPdf fileData="second.pdf" onViewPositionChange={position}/>);
 await act(async()=>{retainedClick?.({pageNumber:2,dest:[1,{name:'Fit'}]});});
 await waitFor(()=>expectPage(2));
 expect(position).toHaveBeenLastCalledWith({page:2,progress:0});
});

it('opens a figure from the original PDF without moving the viewport',async()=>{
 state.document={...document(),blocks:[...document().blocks,{id:'figure',type:'image',page:0,bbox:[.1,.1,.8,.8],image:{number:'1',captions:['Figure 1'],footnotes:[],related_blocks:[]}}]};
 const view=render(<RenderPdf fileData="still.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
 await act(async()=>{});
 const viewport=view.container.querySelector('.pdf-reader-with-study > div') as HTMLElement;
 const scroll=vi.spyOn(viewport,'scrollTo');scroll.mockClear();
 fireEvent.click(view.container.querySelector('.pdf-figure-layer button')!);
 await act(async()=>{await new Promise(resolve=>setTimeout(resolve,150));});
 expect(screen.getByRole('complementary',{name:'visual-study'})).toBeInTheDocument();
 expect(scroll).not.toHaveBeenCalled();
 expectPage(1);
});

it('collects vocabulary from the original PDF selection with its page and sentence',async()=>{
 const add=vi.fn();
 render(<RenderPdf fileData="vocabulary.pdf" onAddVocabularySelection={add}/>);
 await act(async()=>{});
 const page=screen.getAllByTestId('rendered-pdf-page')[0];
 const text=window.document.createElement('span');text.textContent='A resilient approach improves accuracy.';page.append(text);
 Object.defineProperty(page.closest('[data-pdf-page-index]'),'innerText',{value:text.textContent});
 const range=window.document.createRange();range.setStart(text.firstChild!,2);range.setEnd(text.firstChild!,11);
 Object.defineProperty(range,'getBoundingClientRect',{value:()=>({left:100,top:200,right:200,bottom:220,width:100,height:20})});
 Object.defineProperty(range,'getClientRects',{value:()=>[]});
 window.getSelection()?.removeAllRanges();window.getSelection()?.addRange(range);
 fireEvent.mouseUp(text);
 fireEvent.click(screen.getByRole('button',{name:'加入生词'}));
 expect(add).toHaveBeenCalledWith(expect.objectContaining({text:'resilient',context:'A resilient approach improves accuracy.',page:1}));
 expect(screen.queryByRole('dialog',{name:'选中文本操作'})).toBeNull();
 window.getSelection()?.removeAllRanges();
});

it('limits a translated PDF toolbar to pagination, zoom and supplied document actions',async()=>{
 const view=render(<RenderPdf fileData="translation.pdf" pdfToolbarMode="navigation" pdfHeaderEnd={<button>下载译本</button>}/>);
 await act(async()=>{});
 expectPage(1);
 expect(screen.getByRole('button',{name:'pdfReader.zoomIn'})).toBeInTheDocument();
 expect(screen.getByRole('button',{name:'下载译本'}).closest('nav')).toBe(pageButton(1).closest('nav'));
 expect(screen.getByRole('button',{name:'下载译本'}).compareDocumentPosition(pageButton(1)) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
 expect(screen.queryByRole('button',{name:'阅读工具'})).toBeNull();
 expect(view.container.querySelector('.pdf-reader-hand-trigger')).toBeNull();
 expect(view.container.querySelector('.pdf-reader-pin-trigger')).toBeNull();
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.nextPage'}));
 expectPage(2);
});

it('does not restore a stale parent position when zooming after an in-page scroll',async()=>{
 const report=vi.fn();
 const view=render(<RenderPdf fileData="zoom-scroll.pdf" defaultPageWidth={600} viewPosition={{page:1,progress:0}} onViewPositionChange={report}/>);
 await act(async()=>{});
 const viewport=view.container.querySelector('.pdf-reader-with-study')!.firstElementChild as HTMLElement;
 viewport.scrollTop=120;fireEvent.scroll(viewport);
 await waitFor(()=>expect(report).toHaveBeenCalled());
 const scroll=vi.spyOn(viewport,'scrollTo');scroll.mockClear();
 fireEvent.click(screen.getByRole('button',{name:'pdfReader.zoomIn'}));
 expect(scroll.mock.calls.at(-1)?.[0]).toEqual({top:132,behavior:'auto'});
});

it('renders selectable translated text without restoring selection menus',async()=>{
 const view=render(<RenderPdf fileData="selectable-translation.pdf" pdfToolbarMode="navigation" pdfSelectableText/>);
 await act(async()=>{});
 const text=screen.getAllByTestId('pdf-text-layer')[0];
 const range=window.document.createRange();range.selectNodeContents(text);
 window.getSelection()?.removeAllRanges();window.getSelection()?.addRange(range);
 expect(window.getSelection()?.toString()).toBe('Selectable PDF sentence');
 fireEvent.mouseUp(text);
 expect(view.container.querySelector('.pdf-selection-composer')).toBeNull();
 window.getSelection()?.removeAllRanges();
});

it('keeps the React-PDF text layer mounted when opening the selection toolbar', async () => {
 const onTranslate=vi.fn();
 render(<RenderPdf fileData="paper-text.pdf" onTranslateSelection={onTranslate}/>);
 const text=(await screen.findAllByTestId('pdf-text-layer'))[0];
 const initialCallback=state.textLayerReady.get(1);
 expect(initialCallback).toBeTypeOf('function');
 const range=window.document.createRange();range.selectNodeContents(text);
 const rect={left:60,top:160,right:180,bottom:184,width:120,height:24};
 Object.defineProperty(range,'getBoundingClientRect',{value:()=>rect});
 Object.defineProperty(range,'getClientRects',{value:()=>[rect]});
 window.getSelection()?.removeAllRanges();window.getSelection()?.addRange(range);
 try {
  fireEvent.mouseUp(text);
  expect(screen.getByRole('button',{name:'翻译'})).toBeEnabled();
  // React-PDF rebuilds this page's text nodes whenever the callback changes.
  expect(state.textLayerReady.get(1)).toBe(initialCallback);
 } finally {
  window.getSelection()?.removeAllRanges();
 }
});

it('commits a single highlight path and dismisses it with the native selection when clicking the selected text', async () => {
 const view=render(<RenderPdf fileData="selection-highlight.pdf" onNoteSelection={vi.fn()}/>);
 const text=(await screen.findAllByTestId('pdf-text-layer'))[0];
 const page=text.closest('[data-pdf-page-index]')!;
 const rect=new DOMRect(60,160,120,24);
 vi.spyOn(page,'getBoundingClientRect').mockReturnValue(new DOMRect(0,0,600,800));
 const range=window.document.createRange();
 range.selectNodeContents(text);
 const getRects=vi.fn(()=>[rect,new DOMRect(60,188,90,24)]);
 Object.defineProperty(range,'getBoundingClientRect',{value:()=>rect});
 Object.defineProperty(range,'getClientRects',{value:getRects});
 const selection=window.getSelection()!;
 selection.removeAllRanges();
 selection.addRange(range);
 try {
  fireEvent.mouseUp(text,{button:0});
  const highlight=page.querySelector('svg[data-pdf-selection-highlight]');
  expect(highlight?.querySelectorAll('path')).toHaveLength(1);
  expect(view.container.querySelectorAll('[data-pdf-selection-highlight]')).toHaveLength(1);
  expect(page).toHaveAttribute('data-pdf-selection-committed');
  expect(getRects).toHaveBeenCalledTimes(1);
  expect(selection.toString()).toBe('Selectable PDF sentence');

  const input=screen.getByRole('textbox',{name:'向 AI 提问或记笔记'});
  fireEvent.pointerDown(input,{button:0});
  input.focus();
  expect(highlight).toBeInTheDocument();

  fireEvent.pointerDown(text,{button:0});
  expect(selection.isCollapsed).toBe(true);
  expect(highlight).not.toBeInTheDocument();
  expect(page).not.toHaveAttribute('data-pdf-selection-committed');
  expect(screen.queryByRole('dialog',{name:'选中文本操作'})).not.toBeInTheDocument();
 } finally {
  selection.removeAllRanges();
 }
});

it('opens highlights through page hit testing without covering text or links',async()=>{
 const open=vi.fn();
 const view=render(<RenderPdf fileData="note-hit-testing.pdf" pdfSelectableText savedNoteHighlights={[{id:'note',page:1,color:'yellow',rects:[[.1,.2,.4,.24]]}]} onNoteHighlightClick={open}/>);
 await act(async()=>{});
 const text=screen.getAllByTestId('pdf-text-layer')[0];
 const page=text.closest('[data-pdf-page-index]')!;
 vi.spyOn(page,'getBoundingClientRect').mockReturnValue({left:0,top:0,right:600,bottom:800,width:600,height:800,x:0,y:0,toJSON:()=>({})});
 const down=(x:number,y:number)=>fireEvent(text,new MouseEvent('pointerdown',{bubbles:true,clientX:x,clientY:y}));
 down(100,170);fireEvent.click(text,{clientX:100,clientY:170,detail:1});
 expect(open).toHaveBeenCalledWith('note');open.mockClear();
 down(100,170);fireEvent.click(text,{clientX:140,clientY:170,detail:1});
 expect(open).not.toHaveBeenCalled();
 const range=window.document.createRange();range.selectNodeContents(text);
 window.getSelection()?.removeAllRanges();window.getSelection()?.addRange(range);
 down(100,170);fireEvent.click(text,{clientX:100,clientY:170,detail:1});
 expect(open).not.toHaveBeenCalled();window.getSelection()?.removeAllRanges();
 const link=window.document.createElement('a');link.href='#reference';link.textContent='reference';text.append(link);
 down(100,170);fireEvent.click(link,{clientX:100,clientY:170,detail:1});
 expect(open).not.toHaveBeenCalled();
 expect(view.container.querySelector('.pdf-note-highlight-hit')).toBeNull();
 const marker=screen.getByRole('button',{name:'打开笔记'});marker.focus();expect(marker).toHaveFocus();fireEvent.click(marker);
 expect(open).toHaveBeenCalledWith('note');
});

it('opens PDF external annotations in a separate browsing context',async()=>{
 render(<RenderPdf fileData="links.pdf"/>);
 await act(async()=>{});
 expect(state.externalLinkTarget).toBe('_blank');
 expect(state.externalLinkRel).toBe('noopener noreferrer');
});

it('omits redundant study catalog controls while keeping direct PDF study targets',async()=>{
 state.document={...document(),blocks:[...document().blocks,{id:'image',type:'image',page:0,bbox:[.1,.2,.3,.4],image:{captions:['Figure'],footnotes:[],related_blocks:[]}}]};
 const view=render(<RenderPdf fileData="clean-tools.pdf" pdfIRTarget={target} pdfSourceHash="hash"/>);
 await act(async()=>{});
 expect(screen.queryByRole('button',{name:'pdfFormula.openCatalog'})).not.toBeInTheDocument();
 expect(screen.queryByRole('button',{name:'pdfTable.openCatalog'})).not.toBeInTheDocument();
 expect(screen.queryByRole('combobox',{name:'pdfReader.visuals'})).not.toBeInTheDocument();
 expect(view.container.querySelector('.pdf-formula-trigger')).toBeInTheDocument();
 expect(view.container.querySelector('.pdf-table-marker')).toBeInTheDocument();
 expect(view.container.querySelector('.pdf-figure-layer button')).toBeInTheDocument();
});

it.each([true,false])('keeps the note composer on viewport scroll only while editing (focused: %s)',async(focused)=>{
 const note=vi.fn().mockResolvedValue(undefined);
 const view=renderView(<RenderPdf fileData="caption-note.pdf" className="caption-note-viewport" onAskSelection={vi.fn()} onNoteSelection={note}/>);
 await act(async()=>{});
 const page=screen.getAllByTestId('rendered-pdf-page')[0];
 const caption=window.document.createElement('span');caption.textContent='Figure 1: Original caption';page.append(caption);
 const range=window.document.createRange();range.selectNodeContents(caption);
 Object.defineProperty(range,'getBoundingClientRect',{value:()=>({left:100,top:200,right:300,bottom:220,width:200,height:20})});
 Object.defineProperty(range,'getClientRects',{value:()=>[]});
 window.getSelection()?.removeAllRanges();window.getSelection()?.addRange(range);fireEvent.mouseUp(caption);
 fireEvent.click(screen.getByRole('button',{name:'笔记'}));
 const input=screen.getByRole('textbox',{name:'向 AI 提问或记笔记'});input.focus();
 fireEvent.change(input,{target:{value:'Keep this caption insight'}});
 window.getSelection()?.removeAllRanges();window.document.dispatchEvent(new Event('selectionchange'));
 const viewport=view.container.querySelector('.caption-note-viewport')!;
 // Browsers can scroll a focused textarea/caret into view after an input event.
 if(!focused)input.blur();
 fireEvent.scroll(viewport);
 if(!focused){expect(screen.queryByRole('dialog',{name:'选中文本操作'})).toBeNull();expect(note).not.toHaveBeenCalled();return;}
 expect(screen.getByRole('textbox',{name:'向 AI 提问或记笔记'})).toHaveValue('Keep this caption insight');
 fireEvent.click(screen.getByRole('button',{name:'保存笔记'}));
 await waitFor(()=>expect(note).toHaveBeenCalledWith(expect.objectContaining({text:'Figure 1: Original caption',page:1}),'Keep this caption insight','yellow',expect.any(String)));
 await waitFor(()=>expect(screen.queryByRole('dialog',{name:'选中文本操作'})).toBeNull());
});

it('paints imported PDF-space annotation geometry when highlights arrive after the page loads',async()=>{
 const props={fileData:'zotero-annotation.pdf',pdfIRTarget:target,pdfSourceHash:'hash'};
 const view=render(<RenderPdf {...props}/>);
 await act(async()=>{});
 act(()=>{state.pageLoads.get(1)?.(600,800);});
 view.rerender(<RenderPdf {...props} savedNoteHighlights={[{id:'zotero',page:1,color:'yellow',rects:[],pdfRects:[[60,600,180,640]]}]}/>);
 await waitFor(()=>expect(view.container.querySelector('[data-pdf-note-highlight="yellow"] path')).toHaveAttribute('d','M0.1 0.2H0.3V0.25H0.1Z'));
});
it('guide page-only navigation clears an old parent box and exact guide regions use their own page',async()=>{
 const height=vi.spyOn(HTMLElement.prototype,'clientHeight','get').mockReturnValue(800);
 const width=vi.spyOn(HTMLElement.prototype,'clientWidth','get').mockReturnValue(800);
 const props={fileData:'guide.pdf',pdfIRTarget:target,pdfSourceHash:'hash'};
 const view=render(<RenderPdf {...props}/>);await act(async()=>{});
 view.rerender(<RenderPdf {...props} pdfNavigateTo={{id:'table',requestId:1}}/>);
 await waitFor(()=>expect(view.container.querySelector('.pdf-study-highlight')).not.toBeNull());
 view.rerender(<RenderPdf {...props} pdfNavigateToPosition={{page:2,progress:0,requestId:2,sourceLocator:true}}/>);
 await waitFor(()=>expectPage(2));
 expect(view.container.querySelector('.pdf-study-highlight')).toBeNull();
 view.rerender(<RenderPdf {...props} pdfNavigateToPosition={{page:2,progress:.2,requestId:3,sourceLocator:true,bbox:[.1,.3,.7,.4]}}/>);
 await waitFor(()=>expect(view.container.querySelector('.pdf-study-highlight')).toHaveStyle({left:'10%',top:'30%'}));
 height.mockRestore();width.mockRestore();
});

it('does not rewind continued scrolling when the parent echoes a reported page position',async()=>{
 const report=vi.fn();
 const props={fileData:'scroll-feedback.pdf',defaultPageWidth:600,onViewPositionChange:report};
 const view=render(<RenderPdf {...props} viewPosition={{page:1,progress:0}}/>);
 await act(async()=>{});
 const viewport=view.container.querySelector('.pdf-reader-with-study')!.firstElementChild as HTMLElement;
 const scroll=vi.spyOn(viewport,'scrollTo').mockImplementation(options=>{
  if(typeof options==='object')viewport.scrollTop=options.top||0;
 });
 // Cross into page two, then keep moving before React receives the echoed prop.
 viewport.scrollTop=1000;fireEvent.scroll(viewport);
 const reported=report.mock.calls.at(-1)![0];
 expect(reported.page).toBe(2);
 viewport.scrollTop=1100;fireEvent.scroll(viewport);
 scroll.mockClear();
 view.rerender(<RenderPdf {...props} viewPosition={reported}/>);
 expect(viewport.scrollTop).toBe(1100);
 expect(scroll).not.toHaveBeenCalled();
 // Explicit external navigation must still work.
 view.rerender(<RenderPdf {...props} viewPosition={{page:3,progress:.5}}/>);
 expect(scroll).toHaveBeenCalled();
 expectPage(3);
});

it('does not rewind live scrolling when a newly loaded later page changes size',async()=>{
 const width=vi.spyOn(HTMLElement.prototype,'clientWidth','get').mockReturnValue(800);
 const height=vi.spyOn(HTMLElement.prototype,'clientHeight','get').mockReturnValue(600);
 const view=render(<RenderPdf fileData="delayed-page.pdf" defaultPageWidth={600}/>);
 await act(async()=>{});
 const viewport=view.container.querySelector('.pdf-reader-with-study')!.firstElementChild as HTMLElement;
 const scroll=vi.spyOn(viewport,'scrollTo').mockImplementation(options=>{
  if(typeof options==='object')viewport.scrollTop=options.top||0;
 });
 viewport.scrollTop=1000;fireEvent.scroll(viewport);
 // The compositor has advanced, but its next scroll event has not reached React.
 viewport.scrollTop=1100;
 scroll.mockClear();
 await act(async()=>{state.pageLoads.get(3)!(600,900);});
 expect(viewport.scrollTop).toBe(1100);
 expect(scroll).not.toHaveBeenCalled();
 view.unmount();width.mockRestore();height.mockRestore();
});

it('does not cancel scrolling when only an offscreen page height changes',async()=>{
 const width=vi.spyOn(HTMLElement.prototype,'clientWidth','get').mockReturnValue(800);
 const height=vi.spyOn(HTMLElement.prototype,'clientHeight','get').mockReturnValue(600);
 const view=render(<RenderPdf fileData="offscreen-size.pdf" defaultPageWidth={600}/>);
 await act(async()=>{});
 const viewport=view.container.querySelector('.pdf-reader-with-study')!.firstElementChild as HTMLElement;
 viewport.scrollTop=100;fireEvent.scroll(viewport);
 const scroll=vi.spyOn(viewport,'scrollTo');scroll.mockClear();
 await act(async()=>{state.pageLoads.get(3)!(600,900);});
 expect(scroll).not.toHaveBeenCalled();
 view.unmount();width.mockRestore();height.mockRestore();
});

it('ignores older progress acknowledgements after multiple pages load during fast scrolling',async()=>{
 const report=vi.fn();
 const props={fileData:'delayed-ack.pdf',defaultPageWidth:600,onViewPositionChange:report};
 const view=render(<RenderPdf {...props} viewPosition={{page:1,progress:0}}/>);
 await act(async()=>{});
 const viewport=view.container.querySelector('.pdf-reader-with-study')!.firstElementChild as HTMLElement;
 const scroll=vi.spyOn(viewport,'scrollTo').mockImplementation(options=>{
  if(typeof options==='object')viewport.scrollTop=options.top||0;
 });
 viewport.scrollTop=1000;fireEvent.scroll(viewport);
 const pageTwo=report.mock.calls.at(-1)![0];
 viewport.scrollTop=1700;fireEvent.scroll(viewport);
 const pageThree=report.mock.calls.at(-1)![0];
 expect(pageTwo.page).toBe(2);expect(pageThree.page).toBe(3);
 viewport.scrollTop=1800;fireEvent.scroll(viewport);scroll.mockClear();
 view.rerender(<RenderPdf {...props} viewPosition={pageTwo}/>);
 expect(viewport.scrollTop).toBe(1800);
 view.rerender(<RenderPdf {...props} viewPosition={pageThree}/>);
 expect(viewport.scrollTop).toBe(1800);
 expect(scroll).not.toHaveBeenCalled();
 // A fresh navigation object is a command, even if its coordinates were reported.
 view.rerender(<RenderPdf {...props} viewPosition={{...pageTwo}}/>);
 expect(viewport.scrollTop).toBe(1000);
});

it('shows only selectable document content in a control-free metadata preview',async()=>{
 const report=vi.fn();
 const view=render(<RenderPdf fileData="metadata-preview.pdf" pdfToolbarMode="none" pdfSelectableText defaultPageWidth={600} onViewPositionChange={report}/>);
 await act(async()=>{});
 expect(view.container.querySelector('.pdf-reader-header')).toBeNull();
 expect(screen.queryByRole('button')).toBeNull();
 expect(screen.queryByRole('navigation')).toBeNull();
 expect(screen.getAllByTestId('pdf-text-layer').length).toBeGreaterThan(0);
 const viewport=view.container.querySelector('.pdf-reader-with-study')!.firstElementChild as HTMLElement;
 viewport.scrollTop=1000;fireEvent.scroll(viewport);
 expect(viewport.scrollTop).toBe(1000);
 expect(report).toHaveBeenLastCalledWith(expect.objectContaining({page:2}));
});

it('uses the result list for source location and opens the original study dialog', async () => {
  const item = {block_id:'formula', summary:'作者对两组结果取平均值'};
  const get = vi.spyOn(readingApi,'getReadingPreparation').mockImplementation(async (_ds,_doc,id) => ({
    status:'succeeded', source_sha256:'hash',
    capabilities:[{id:'formula',status:'succeeded',completed:1,total:1,results:[id ? {...item,explanation:{summary:item.summary,symbols:[],steps:[{text:'逐项求和后除以组数',inferred:false,evidence_ids:[]}],evidence:[],warnings:[]}} : item]}],
  }));
  const prepare = vi.spyOn(readingApi,'prepareReading');
  const host = globalThis.document.createElement('aside');
  globalThis.document.body.append(host);
  const open = vi.fn();
  const props = {fileData:'paper.pdf',pdfIRTarget:target,pdfSourceHash:'hash',onOpenStudyResults:open};
  const view = render(<RenderPdf {...props} studyResultsHost={host}/>);
  try {
    fireEvent.click(await within(host).findByRole('button',{name:/公式（编号待核对） · 第 1 页$/}));
    expect(screen.getByRole('dialog',{name:'原文解读'})).toBeInTheDocument();
    expect(screen.getByRole('complementary',{name:'formula-study'})).toBeInTheDocument();
    expect(host).not.toHaveTextContent(item.summary);
    expect(host).not.toHaveTextContent('逐项求和后除以组数');
    expect(view.container.querySelector('.pdf-study-highlight')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button',{name:'关闭原文解读'}));
    const viewport = view.container.querySelector('.pdf-reader-with-study')!.firstElementChild as HTMLElement;
    viewport.scrollTop=312;
    view.rerender(<RenderPdf {...props} studyResultsHost={null}/>);
    expect(view.container.querySelector('.pdf-study-highlight')).toBeNull();
    expect(viewport.scrollTop).toBe(312);
    fireEvent.click(screen.getByRole('button',{name:'pdfFormula.view'}));
    expect(screen.getByRole('dialog',{name:'原文解读'})).toBeInTheDocument();
    expect(open).not.toHaveBeenCalled();
    expect(prepare).not.toHaveBeenCalled();
  } finally {
    view.unmount();host.remove();get.mockRestore();prepare.mockRestore();
  }
});

it('opens a table result in the original visual study dialog', async () => {
  const get = vi.spyOn(readingApi,'getReadingPreparation').mockResolvedValue({
    status:'succeeded',source_sha256:'hash',capabilities:[{id:'table',status:'succeeded',completed:1,total:1,results:[{block_id:'table',summary:'表格对比结果'}]}],
  });
  const host = globalThis.document.createElement('aside');
  globalThis.document.body.append(host);
  const view = render(<RenderPdf fileData="table-result.pdf" pdfIRTarget={target} pdfSourceHash="hash" onOpenStudyResults={()=>{}} studyResultsHost={host}/>);
  try {
    fireEvent.click(await within(host).findByRole('button',{name:/表（编号待核对） · 第 1 页$/}));
    expect(screen.getByRole('dialog',{name:'原文解读'})).toBeInTheDocument();
    expect(screen.getByRole('complementary',{name:'visual-study'})).toBeInTheDocument();
    expect(host).not.toHaveTextContent('表格对比结果');
    expect(view.container.querySelector('.pdf-study-highlight')).toBeInTheDocument();
  } finally {
    view.unmount();host.remove();get.mockRestore();
  }
});

it('exposes hash-checked citation data for a regular PDF without enabling paper preparation',()=>{
 const notify=vi.fn();
 const props={fileData:'regular.pdf',citationIRTarget:{...target,canWrite:false},pdfSourceHash:'hash',onPdfIRDocumentChange:notify};
 const view=render(<RenderPdf {...props}/>);
 expect(notify).toHaveBeenLastCalledWith(state.document);
 expect(view.container.querySelector('.pdf-study-highlight')).toBeNull();
 expect(state.start).not.toHaveBeenCalled();
 view.rerender(<RenderPdf {...props} pdfSourceHash="different"/>);
 expect(notify).toHaveBeenLastCalledWith(undefined);
});
