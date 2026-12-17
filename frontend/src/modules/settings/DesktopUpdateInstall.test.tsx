import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import type { DesktopUpdateState } from "@/runtime/desktopUpdates";
vi.mock("react-i18next", () => ({ useTranslation: () => ({ t: (key: string, options?: {count?:number}) => options?.count === undefined ? key : `${key}:${options.count}` }) }));
import DesktopUpdateSettings, { DesktopUpdateNotice } from "./DesktopUpdateSettings";
let listener: (state: DesktopUpdateState) => void;
const install=vi.fn(), later=vi.fn(), download=vi.fn(), reveal=vi.fn(), dismissNotice=vi.fn();
const base: DesktopUpdateState={revision:1,phase:"available",currentVersion:"1.0.0",nextVersion:"1.1.0",releaseId:"fixture-r2",canInstall:true};
let current: DesktopUpdateState & { choices?: { releaseId: string; version: string }[] };
beforeEach(()=>{
  vi.clearAllMocks();current={...base};
  Object.assign(window,{lazymindDesktop:{updateStatus:async()=>current,updateInstall:install,updateLater:later,updateDownload:download,updateReveal:reveal,updateDismissNotice:dismissNotice,onUpdateState:(fn:typeof listener)=>{listener=fn;return()=>{};}}});
  install.mockResolvedValue({...base,revision:2,phase:"downloading",updating:true});
  later.mockResolvedValue({...base,revision:9,phase:"downloaded",updating:false,packageAvailable:true});
});
afterEach(()=>{cleanup();Reflect.deleteProperty(window,"lazymindDesktop");});
it.each(["settings", "notice"])("requires a choice even for one preview and cancels safely in %s", async surface => {
  const preview = { releaseId: "preview-id", version: "1.2.0-beta.7" };
  current = { ...base, releaseId: preview.releaseId, nextVersion: preview.version, choices: [preview] };
  render(<MemoryRouter>{surface === "settings" ? <DesktopUpdateSettings /> : <DesktopUpdateNotice />}</MemoryRouter>);
  const open = await screen.findByRole("button", { name: "desktopUpdates.install" });
  fireEvent.click(open);
  expect(install).not.toHaveBeenCalled();
  expect(download).not.toHaveBeenCalled();
  const dialog = await screen.findByRole("dialog");
  expect(dialog).toHaveTextContent(preview.version);
  expect(dialog).not.toHaveTextContent("desktopUpdates.recommended");
  expect(dialog).not.toHaveTextContent(preview.releaseId);
  fireEvent.click(screen.getByRole("button", { name: "common.cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(install).not.toHaveBeenCalled();
  fireEvent.click(open);
  fireEvent.click(await screen.findByRole("button", { name: /1\.2\.0-beta\.7/ }));
  await waitFor(() => expect(install).toHaveBeenCalledWith(preview.releaseId));
  expect(install).toHaveBeenCalledOnce();
});

it.each([true, false])("offers the recommended stable version and the chosen preview, install=%s", async canInstall => {
  const choices = [{ releaseId: "fixture-r2", version: "1.1.0" }, { releaseId: "private-id", version: "1.2.0-rc.2" }];
  current = { ...base, canInstall, choices };
  download.mockResolvedValue({ ...current, revision: 2, phase: "downloading" });
  render(<DesktopUpdateSettings />);
  fireEvent.click(await screen.findByRole("button", { name: canInstall ? "desktopUpdates.install" : "desktopUpdates.download" }));
  expect(download).not.toHaveBeenCalled();
  expect(install).not.toHaveBeenCalled();
  const stable = await screen.findByRole("button", { name: /1\.1\.0/ });
  expect(stable).toHaveTextContent("desktopUpdates.recommended");
  fireEvent.click(canInstall ? stable : screen.getByRole("button", { name: /1\.2\.0-rc\.2/ }));
  await waitFor(() => expect(canInstall ? install : download).toHaveBeenCalledWith(canInstall ? "fixture-r2" : "private-id"));
  expect(canInstall ? download : install).not.toHaveBeenCalled();
});

it("offers one update and restart action and shows that downloading is not installation",async()=>{
  render(<DesktopUpdateSettings/>);fireEvent.click(await screen.findByRole("button",{name:"desktopUpdates.install"}));
  await waitFor(()=>expect(install).toHaveBeenCalledWith("fixture-r2"));expect(download).not.toHaveBeenCalled();
  expect(await screen.findByRole("button",{name:"desktopUpdates.later"})).toBeEnabled();expect(screen.queryByText("desktopUpdates.installed")).not.toBeInTheDocument();
});
it("keeps waiting and countdown visible globally with a working later action",async()=>{
  current={...base,phase:"waiting",updating:true};render(<MemoryRouter><DesktopUpdateNotice/></MemoryRouter>);
  expect(await screen.findByText("desktopUpdates.waiting")).toBeInTheDocument();
  act(()=>listener({...current,revision:3,phase:"countdown",secondsRemaining:10}));expect(screen.getByText("desktopUpdates.countdown:10")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button",{name:"desktopUpdates.later"}));await waitFor(()=>expect(later).toHaveBeenCalledOnce());
  expect(await screen.findByText("desktopUpdates.noticeDownloaded")).toBeInTheDocument();
});
it("reopening requires explicit continue and never updates on mount",async()=>{
  current={...base,phase:"interrupted",pendingUpdate:true};render(<DesktopUpdateSettings/>);
  expect(await screen.findByText("desktopUpdates.interruptedUpdate")).toBeInTheDocument();expect(install).not.toHaveBeenCalled();
  expect(screen.getByRole("button",{name:"desktopUpdates.check"})).toBeDisabled();fireEvent.click(screen.getByRole("button",{name:"desktopUpdates.continueUpdate"}));
  await waitFor(()=>expect(install).toHaveBeenCalledWith("fixture-r2"));
});
it.each(["settings", "notice"])("can clear a withdrawn pending update from %s", async surface => {
  current = { revision: 2, phase: "checking", currentVersion: "1.0.0", pendingUpdate: true, canInstall: true };
  later.mockResolvedValue({ ...current, revision: 4, phase: "idle", pendingUpdate: false });
  render(<MemoryRouter>{surface === "settings" ? <DesktopUpdateSettings /> : <DesktopUpdateNotice />}</MemoryRouter>);
  await screen.findByRole("button", { name: "desktopUpdates.later" });
  act(() => listener({ ...current, revision: 3, phase: "up_to_date" }));
  fireEvent.click(screen.getByRole("button", { name: "desktopUpdates.later" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "desktopUpdates.later" })).not.toBeInTheDocument());
  expect(later).toHaveBeenCalledOnce();
  expect(install).not.toHaveBeenCalled();
});
it("uncertain installation exposes the retained package and repair instructions without retrying install",async()=>{
  current={...base,phase:"repair",packageAvailable:true,reason:"update_incomplete"};render(<DesktopUpdateSettings/>);
  expect(await screen.findByText("desktopUpdates.repair")).toBeInTheDocument();expect(screen.getByRole("alert")).toHaveTextContent("desktopUpdates.reasons.update_incomplete");
  expect(screen.queryByRole("button",{name:"desktopUpdates.install"})).not.toBeInTheDocument();expect(screen.queryByRole("button",{name:"desktopUpdates.continueUpdate"})).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button",{name:"desktopUpdates.reveal"}));await waitFor(()=>expect(reveal).toHaveBeenCalledOnce());
});
it("a confirmed new version is the only successful completion notice",async()=>{
  current={...base,phase:"installing",updating:true};render(<MemoryRouter><DesktopUpdateNotice/></MemoryRouter>);
  expect(await screen.findByText("desktopUpdates.installing")).toBeInTheDocument();expect(screen.queryByRole("button",{name:"desktopUpdates.later"})).not.toBeInTheDocument();
  act(()=>listener({...base,revision:4,phase:"installed",currentVersion:"1.1.0"}));expect(screen.getByText("desktopUpdates.installed")).toBeInTheDocument();
});
it.each(["available", "installed"] as const)("closes the %s banner and shows a new version when discovered", async phase => {
  const notice = { id: `${phase}:1.1.0`, dismissed: false };
  current = { ...base, phase, currentVersion: phase === "installed" ? "1.1.0" : base.currentVersion, notice };
  dismissNotice.mockResolvedValue({ ...current, revision: 2, notice: { ...notice, dismissed: true } });
  render(<MemoryRouter><DesktopUpdateNotice /></MemoryRouter>);

  fireEvent.click(await screen.findByRole("button", { name: "common.close" }));
  await waitFor(() => expect(screen.queryByRole("status")).not.toBeInTheDocument());
  expect(dismissNotice).toHaveBeenCalledWith(notice.id);
  expect(install).not.toHaveBeenCalled();
  expect(later).not.toHaveBeenCalled();

  act(() => listener({ ...current, revision: 3, phase: "available", nextVersion: "1.2.0", notice: { id: "available:1.2.0", dismissed: false } }));
  expect(screen.getByRole("link", { name: "desktopUpdates.details" })).toBeInTheDocument();
});
it("component incompatibility explains the block and permits checking without offering installation",async()=>{
  current={revision:3,phase:"blocked",currentVersion:"1.0.0",canInstall:true,reason:"component_update_incompatible",pendingUpdate:false,pendingDownload:false};
  render(<DesktopUpdateSettings/>);
  expect(await screen.findByRole("alert")).toHaveTextContent("desktopUpdates.reasons.component_update_incompatible");
  expect(screen.getByRole("button",{name:"desktopUpdates.check"})).toBeEnabled();
  expect(screen.queryByRole("button",{name:"desktopUpdates.install"})).not.toBeInTheDocument();
  expect(screen.queryByRole("button",{name:"desktopUpdates.continueUpdate"})).not.toBeInTheDocument();
  expect(screen.queryByText("desktopUpdates.repair")).not.toBeInTheDocument();
});

it.each(["settings", "notice"])("offers only a cancellation retry for unfinished cleanup in %s", async surface => {
  current = { ...base, phase: "error", reason: "update_record_write", pendingUpdate: true, pendingCancellation: true };
  render(<MemoryRouter>{surface === "settings" ? <DesktopUpdateSettings /> : <DesktopUpdateNotice />}</MemoryRouter>);
  const retry = await screen.findByRole("button", { name: "desktopUpdates.cancelUpdate" });
  expect(screen.queryByRole("button", { name: "desktopUpdates.continueUpdate" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "desktopUpdates.install" })).not.toBeInTheDocument();
  fireEvent.click(retry);
  await waitFor(() => expect(later).toHaveBeenCalledTimes(1));
  expect(install).not.toHaveBeenCalled();
});
