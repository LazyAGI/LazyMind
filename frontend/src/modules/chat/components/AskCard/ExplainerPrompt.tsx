/** Treat consecutive section markers as an outline; keep ordinary numbers and formulas in prose. */
export function numberedOutline(text: string) {
  const markers = Array.from(text.matchAll(
    /([①-⑳])|(?:^|(?<=[\s：:；;。？！?!→]))(?:[(（](\d{1,2})[)）]|(\d{1,2})[.、)）](?!\d)|([一二三四五六七八九十])、)/gu,
  ));
  if (markers.length < 2) return null;
  const items: string[] = [];
  for (const [index, marker] of markers.entries()) {
    const ordinal = marker[1] ? marker[1].codePointAt(0)! - 0x245f
      : marker[4] ? "一二三四五六七八九十".indexOf(marker[4]) + 1 : Number(marker[2] || marker[3]);
    if (ordinal !== index + 1) return null;
    let item = text.slice(marker.index! + marker[0].length, markers[index + 1]?.index).trim();
    if (index + 1 < markers.length) item = item.replace(/\s*→$/, "").trimEnd();
    if (!item) return null;
    items.push(item);
  }
  return { lead: text.slice(0, markers[0].index).trim(), items };
}

type PromptProps = {
  text: string;
  className: string;
  heading?: { id: string; fallback: string; ref: React.Ref<HTMLHeadingElement> };
};

export function ExplainerPrompt({ text, className, heading }: PromptProps) {
  const outline = numberedOutline(text);
  const lead = outline ? outline.lead : text;
  return <div className={className}>
    {heading
      ? <h4 id={heading.id} ref={heading.ref} tabIndex={-1} className="explainer-ask__question-heading">
        {lead || heading.fallback}
      </h4>
      : lead && <p>{lead}</p>}
    {outline && <ol className="explainer-ask__outline">
      {outline.items.map((item, index) => <li key={index}>{item}</li>)}
    </ol>}
  </div>;
}
