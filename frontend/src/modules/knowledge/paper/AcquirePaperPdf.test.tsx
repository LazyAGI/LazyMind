import {cleanup,fireEvent,render,screen,waitFor} from "@testing-library/react";
import {afterEach,beforeEach,expect,it,vi} from "vitest";
import {installDesktopTestDOM} from "@/test/desktopResourceFixtures";
import type {ImportOperation} from "../api/academicReferences";
import AcquirePaperPdf from "./AcquirePaperPdf";

const api=vi.hoisted(()=>vi.fn());
vi.mock("../api/academicReferences",()=>({acquireLibraryPDF:api}));
const scope={dataset:"ds",isCurrentScope:vi.fn(()=>true),onAccessFailure:vi.fn()};
const props={scope,paperId:"paper",revision:7,disabled:false,operations:[],refresh:vi.fn()};
beforeEach(()=>{installDesktopTestDOM();vi.resetAllMocks();scope.isCurrentScope.mockReturnValue(true);});
afterEach(cleanup);

it("reuses an uncertain request and only renews the key after a terminal operation",async()=>{
    api.mockRejectedValueOnce(new Error("timeout")).mockResolvedValue({batch_id:"b",status:"pending"});
    const {rerender}=render(<AcquirePaperPdf {...props}/>);
    fireEvent.click(screen.getByRole("button"));
    await screen.findByRole("alert");
    fireEvent.click(screen.getByRole("button"));
    await waitFor(()=>expect(props.refresh).toHaveBeenCalledOnce());
    expect(api.mock.calls[0]).toEqual(["ds","paper",7,expect.any(String)]);
    expect(api.mock.calls[1]).toEqual(api.mock.calls[0]);
    expect(screen.getByRole("button")).toBeDisabled();
    rerender(<AcquirePaperPdf {...props} operations={[{target_dataset_id:"ds",id:"b",status:"failed"} as ImportOperation]}/>);
    fireEvent.click(await screen.findByRole("button",{name:"重新查找 PDF"}));
    await waitFor(()=>expect(props.refresh).toHaveBeenCalledTimes(2));
    expect(api.mock.calls[2][3]).not.toBe(api.mock.calls[1][3]);
});
it("revalidates access on loss of the paper and ignores stale sessions",async()=>{
    api.mockRejectedValue({response:{status:404}});
    render(<AcquirePaperPdf {...props}/>);
    fireEvent.click(screen.getByRole("button"));
    await waitFor(()=>expect(scope.onAccessFailure).toHaveBeenCalledOnce());
    scope.isCurrentScope.mockReturnValue(false);
    fireEvent.click(screen.getByRole("button"));
    expect(api).toHaveBeenCalledOnce();
    expect(props.refresh).not.toHaveBeenCalled();
});

it("stops repeated acquisition when the existing original needs manual reassociation",async()=>{
    api.mockRejectedValue({response:{status:409,data:{code:"PDF_REASSOCIATION_REQUIRED"}}});
    render(<AcquirePaperPdf {...props}/>);
    fireEvent.click(screen.getByRole("button"));
    expect(await screen.findByRole("alert")).toHaveTextContent("重新关联");
    expect(screen.getByRole("button")).toBeDisabled();
    fireEvent.click(screen.getByRole("button"));
    expect(api).toHaveBeenCalledOnce();
});
