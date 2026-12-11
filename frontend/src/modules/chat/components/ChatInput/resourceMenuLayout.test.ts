import { resolve } from "node:path";
import { compile } from "sass";
import { describe, expect, it } from "vitest";

const css = compile(resolve(__dirname, "index.scss"), { style: "expanded" }).css;

describe("compact resource menu layout", () => {
  it("keeps the add-resource trigger visible while the composer is idle", () => {
    expect(css).not.toMatch(/chat-input-surface[^}]+chat-add-resource-trigger[^}]+opacity:\s*0/);
  });

  it("fits the add-resource popover to its labels within the viewport", () => {
    const rule = css.match(/\.chat-add-resource-popover \.ant-popover-inner\s*\{([^}]+)\}/)?.[1];
    expect(rule).toContain("width: max-content");
    expect(rule).toContain("min-width: min(172px, 100vw - 24px)");
    expect(rule).toContain("max-width: calc(100vw - 24px)");
  });

  it("caps all composer menus to the viewport without forcing a short menu to fill it", () => {
    const rule = css.match(/\.chat-composer-menu \.ant-popover-inner,\s*\.chat-composer-menu\.local-workspace-permission-menu\s*\{([^}]+)\}/)?.[1];
    expect(rule).toContain("width: min(320px, 100vw - 24px)");
    expect(rule).toContain("max-height: min(360px, 100dvh - 24px)");
    expect(rule).not.toMatch(/(?:^|;)\s*height:/);
  });
});
