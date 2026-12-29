import { Tooltip, type TooltipProps } from "antd";
import { useRef, useState, type ComponentRef } from "react";

/** Measure the trigger on demand, including text clipped by a multi-line clamp. */
export default function OverflowTooltip(
  props: Pick<TooltipProps, "children" | "title" | "placement" | "mouseEnterDelay">,
) {
  const ref = useRef<ComponentRef<typeof Tooltip>>(null);
  const [open, setOpen] = useState(false);
  return (
    <Tooltip
      {...props}
      ref={ref}
      open={open}
      destroyOnHidden
      trigger={["hover", "focus"]}
      onOpenChange={(next: boolean) => {
        const node = ref.current?.nativeElement;
        setOpen(Boolean(next && node && (node.scrollWidth > node.clientWidth || node.scrollHeight > node.clientHeight)));
      }}
    />
  );
}
