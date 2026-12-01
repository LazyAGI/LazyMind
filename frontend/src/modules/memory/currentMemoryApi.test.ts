import { describe, expect, it, vi } from "vitest";
import { isPreferenceOrganizing, patchProfileMemory, USER_PROFILE_CHANGED_EVENT } from "./currentMemoryApi";

const request = vi.hoisted(() => vi.fn());
vi.mock("@/components/request", () => ({ axiosInstance: { defaults: {}, request }, BASE_URL: "" }));

it("notifies the home page only after a profile change is saved", async () => {
  const changed = vi.fn();
  window.addEventListener(USER_PROFILE_CHANGED_EVENT, changed);
  try {
    const patch = { operations: [{ op: "clear" as const, path: "identity.preferred_name" }] };
    request.mockRejectedValueOnce(new Error("offline"));
    await expect(patchProfileMemory(patch)).rejects.toThrow("offline");
    expect(changed).not.toHaveBeenCalled();
    request.mockResolvedValueOnce({ data: { data: { document: {}, updated_at: 1 } } });
    await patchProfileMemory(patch);
    expect(changed).toHaveBeenCalledTimes(1);
  } finally {
    window.removeEventListener(USER_PROFILE_CHANGED_EVENT, changed);
  }
});

describe("isPreferenceOrganizing", () => {
  it("recognizes the reassigned maintenance code", () => {
    expect(isPreferenceOrganizing({ response: { data: { code: 2002361 } } })).toBe(true);
  });

  it("recognizes the semantic error code", () => {
    expect(isPreferenceOrganizing({
      response: { data: { data: { error_code: "preference_organizing" } } },
    })).toBe(true);
  });

  it.each([2002321, 2002322, 2002323, 2002324, 2002325, 2002326, 2002365, 2002366])(
    "does not treat unrelated error %i as an Organizer write freeze",
    (code) => {
      expect(isPreferenceOrganizing({ response: { data: { code } } })).toBe(false);
    },
  );

  it.each([undefined, null, {}, new Error("network error")])(
    "handles missing response data: %s",
    (error) => {
      expect(isPreferenceOrganizing(error)).toBe(false);
    },
  );
});
