import { ConfigProvider } from "antd";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it } from "vitest";
import OverflowTooltip from "./OverflowTooltip";

it("measures clipping again on each focus and does not repeat a visible label", async () => {
  render(<ConfigProvider theme={{ token: { motion: false } }}>
    <OverflowTooltip title="Full title"><button>Title</button></OverflowTooltip>
  </ConfigProvider>);
  const trigger = screen.getByRole("button");
  expect(trigger).not.toHaveAttribute("title");
  fireEvent.focus(trigger);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.blur(trigger);
  Object.defineProperty(trigger, "scrollWidth", { value: 200 });
  fireEvent.focus(trigger);
  expect(await screen.findByRole("tooltip")).toHaveTextContent("Full title");
  fireEvent.blur(trigger);
  await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
});

it("shows the full text for a multi-line clamp on hover", async () => {
  render(<OverflowTooltip title="Full title"><span>Preview</span></OverflowTooltip>);
  const trigger = screen.getByText("Preview");
  Object.defineProperty(trigger, "scrollHeight", { value: 60 });
  fireEvent.mouseOver(trigger);
  expect(await screen.findByRole("tooltip")).toHaveTextContent("Full title");
});
