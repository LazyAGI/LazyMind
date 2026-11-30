import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import "@/i18n";
import PreferenceConfigNotice from ".";

const api = vi.hoisted(() => ({ preferences: vi.fn(), profile: vi.fn() }));
vi.mock("@/modules/user/uiPreferencesApi", () => ({
  fetchUserUiPreferences: api.preferences,
  patchUserUiPreferences: vi.fn(),
  USER_UI_PREFERENCES_CHANGED_EVENT: "preferences-changed",
}));
vi.mock("@/modules/memory/currentMemoryApi", () => ({
  getProfileMemory: api.profile,
  USER_PROFILE_CHANGED_EVENT: "profile-saved",
}));
vi.mock("@/components/auth", () => ({ AUTH_USER_CHANGE_EVENT: "user-changed" }));

const mount = () => act(async () => {
  render(<MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}><PreferenceConfigNotice /></MemoryRouter>);
});
const snapshot = (name: string, languages: string[] = []) => ({
  document: { identity: { name }, locale: { languages }, metadata: "ignored" },
  presentation: { sections: [{ fields: [{ path: "identity.name" }, { path: "locale.languages" }] }] },
});
beforeEach(() => vi.resetAllMocks());
afterEach(cleanup);

it.each([
  [true, false, false, false],
  [false, true, false, true],
  [false, true, true, false],
])("uses profile=%s independently of rules=%s and dismissal=%s", async (profile, rules, dismissed, visible) => {
  api.preferences.mockResolvedValue({
    user_profile_configured: profile,
    user_preference_configured: rules,
    chat_preference_notice_dismissed: dismissed,
  });
  await mount();
  expect(Boolean(screen.queryByRole("alert"))).toBe(visible);
  expect(api.profile).not.toHaveBeenCalled();
});

it.each([
  [snapshot("Alex"), false],
  [snapshot("", ["zh-CN"]), false],
  [snapshot(" ", ["", "  "]), true],
])("reads editable profile fields on older Core", async (profile, visible) => {
  api.preferences.mockResolvedValue({ user_preference_configured: true });
  api.profile.mockResolvedValue(profile);
  await mount();
  expect(api.profile).toHaveBeenCalledTimes(1);
  expect(Boolean(screen.queryByRole("alert"))).toBe(visible);
});

it("keeps the notice hidden when the profile read fails, then checks again on focus", async () => {
  api.preferences.mockResolvedValue({});
  api.profile.mockRejectedValueOnce(new Error("offline")).mockResolvedValue(snapshot(""));
  await mount();
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  await act(async () => { fireEvent.focus(window); });
  expect(screen.getByRole("alert")).toBeInTheDocument();
});

it("ignores a stale initial read after saving and rechecks when the last field is cleared", async () => {
  let finish!: (profile: unknown) => void;
  api.preferences.mockResolvedValue({});
  api.profile.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }))
    .mockResolvedValueOnce(snapshot("Alex"))
    .mockResolvedValueOnce(snapshot(""));
  await mount();
  await act(async () => { window.dispatchEvent(new Event("profile-saved")); });
  await act(async () => { finish(snapshot("")); });
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  await act(async () => { window.dispatchEvent(new Event("profile-saved")); });
  expect(screen.getByRole("alert")).toBeInTheDocument();
});
