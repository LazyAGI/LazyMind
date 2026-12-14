import { describe, expect, it } from "vitest";
import {
  skillOrganizeErrorText,
  skillOrganizeModeLabel,
  skillOrganizeStatusLabel,
} from "./skillOrganizeCopy";

const t = (key: string) => key;

describe("skillOrganizeCopy", () => {
  it("maps status and mode to copy keys", () => {
    expect(skillOrganizeStatusLabel("failed", t)).toBe("admin.memorySkillOrganizeStatusFailed");
    expect(skillOrganizeStatusLabel("skipped", t, "skill_organize_no_changes")).toBe("admin.memorySkillOrganizeNoChanges");
    expect(skillOrganizeStatusLabel("completed", t)).toBe("admin.memorySkillOrganizeStatusCompleted");
    expect(skillOrganizeModeLabel("light", t)).toBe("admin.memorySkillOrganizeLight");
    expect(skillOrganizeModeLabel("deep", t)).toBe("admin.memorySkillOrganizeDeep");
  });

  it("keeps Chinese errors and replaces English ones", () => {
    expect(skillOrganizeErrorText("", "缺少 SKILL.md", t)).toBe("缺少 SKILL.md");
    expect(
      skillOrganizeErrorText("", "review failed: Skill name '写作' is invalid", t),
    ).toBe("admin.memorySkillOrganizeFailed");
    expect(skillOrganizeErrorText("skill_organize_invalid_package", "missing SKILL.md", t)).toBe(
      "admin.memorySkillOrganizeInvalidPackage",
    );
    expect(skillOrganizeErrorText("skill_organize_draft_conflict", "draft conflict", t)).toBe(
      "admin.memorySkillOrganizeDraftConflict",
    );
  });
  it.each([
    ["skill_organize_model_unavailable", "ModelUnavailable"],
    ["skill_organize_model_timeout", "ModelTimeout"],
    ["skill_organize_source_changed", "SourceChanged"],
    ["skill_organize_invalid_plan", "InvalidPlan"],
    ["skill_organize_model_transport", "ModelUnavailable"],
    ["skill_organize_model_response", "ModelResponse"],
  ])("displays typed failure %s without relying on message language", (code, suffix) => {
    expect(skillOrganizeErrorText(code, "provider failure", t)).toBe(`admin.memorySkillOrganize${suffix}`);
  });
});
