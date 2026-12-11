/** Open at the trigger, shift into view horizontally and flip above when necessary. */
export const composerMenuPlacement = {
  placement: "bottomLeft",
  arrow: false,
  align: { overflow: { shiftX: true, adjustY: true } },
} as const;

export const composerMenuMaxHeight = 360;
