import { beforeEach, expect, it, vi } from 'vitest';
import { searchPdfText } from './pdfTextEvidence';
import { formatEvidence } from './originalEvidence';

const api = vi.hoisted(() => ({
    get:vi.fn(), metadata:vi.fn(), open:vi.fn(), destroy:vi.fn(), cleanup:vi.fn(),
}));
vi.mock('@/components/request',()=>({axiosInstance:{get:api.get},BASE_URL:''}));
vi.mock('../utils/request',()=>({DocumentServiceApi:()=>({documentServiceGetDocument:api.metadata}),normalizeProxyableUrl:(url:string)=>url}));
vi.mock('react-pdf',()=>({pdfjs:{GlobalWorkerOptions:{},getDocument:api.open}}));
vi.mock('../utils/fileHash',()=>({computeBufferSha256:async ()=>'verified'}));
beforeEach(()=>{
    vi.resetAllMocks();
    api.metadata.mockResolvedValue({data:{download_file_url:'/original',file_url:'/preview'}});
    api.get.mockResolvedValue({data:new ArrayBuffer(8)});
    api.destroy.mockResolvedValue(undefined);
});
function mockPDF(pages:string[]) {
    const getPage = vi.fn(async (index:number) => ({
        getTextContent:async () => ({items:[{str:pages[index-1],hasEOL:true}]}),
        cleanup:api.cleanup,
    }));
    api.open.mockReturnValue({promise:Promise.resolve({numPages:pages.length,getPage}),destroy:api.destroy});
    return getPage;
}
it('matches within physical pages and marks copied text as page evidence', async () => {
    mockPDF(['different', 'Blackwell', 'diﬀerent Blackwell', 'different Blackwell2']);
    const signal = new AbortController().signal;
    const hits = await searchPdfText('d','p','verified',['different','blackwell'],signal);
    expect(hits.count).toBe(1);
    expect(hits.passages[0].page).toBe(3);
    expect(formatEvidence({title:'Paper'},hits.passages[0])).toContain('仅确认同页');
    expect(api.get).toHaveBeenCalledWith(expect.stringMatching(/original$/),expect.objectContaining({signal}));
    expect(api.cleanup).toHaveBeenCalledTimes(4);
    expect(api.destroy).toHaveBeenCalledOnce();
});
it('does not search a replacement with a stale paper hash', async () => {
    await expect(searchPdfText('d','p','old',['term'],new AbortController().signal)).rejects.toThrow('PDF_VERSION_CHANGED');
    expect(api.open).not.toHaveBeenCalled();
});
it('stops after cancellation and releases the worker once', async () => {
    const controller = new AbortController();
    const getPage = mockPDF(['page','page','page']);
    api.cleanup.mockImplementationOnce(()=>controller.abort());
    await expect(searchPdfText('d','p',undefined,['page'],controller.signal)).rejects.toThrow();
    expect(getPage).toHaveBeenCalledTimes(1);
    expect(api.destroy).toHaveBeenCalledOnce();
});
