import { describe, expect, it } from "vitest";
import { isVocabularyEnabled } from "./mode";

describe("isVocabularyEnabled", () => {
  it("provides vocabulary by default", () => {
    expect(isVocabularyEnabled()).toBe(true);
  });
});
