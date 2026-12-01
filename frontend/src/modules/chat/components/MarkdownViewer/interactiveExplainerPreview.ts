const FRAGMENT_NAVIGATION = `
(() => {
  const followFragment = (event) => {
    if (event.defaultPrevented) return;
    const href = event.target?.closest?.("a[href]")?.getAttribute("href");
    if (!href?.startsWith("#")) return;

    // A bare fragment in srcdoc resolves against the host application's URL.
    event.preventDefault();
    if (event.type === "auxclick") return;
    let fragment = href.slice(1);
    if (!fragment) {
      document.defaultView?.scrollTo({ top: 0 });
      return;
    }
    try {
      fragment = decodeURIComponent(fragment);
    } catch {
      // A malformed escape can still be part of a literal element ID.
    }
    const target = document.getElementById(fragment)
      || Array.from(document.getElementsByName(fragment)).find((element) => element.tagName === "A");
    if (!target) return;

    target.scrollIntoView({ block: "start" });
    if (typeof target.focus === "function") {
      if (target.tabIndex < 0 && !target.hasAttribute("tabindex")) {
        target.setAttribute("tabindex", "-1");
        target.addEventListener("blur", () => target.removeAttribute("tabindex"), { once: true });
      }
      target.focus({ preventScroll: true });
    }
  };
  document.addEventListener("click", followFragment);
  document.addEventListener("auxclick", followFragment);
})();
`;

export function explainerSourceLinks(html: string): { url: string; title: string }[] {
  const document = new DOMParser().parseFromString(html, "text/html");
  const links = new Map<string, string>();
  for (const anchor of document.querySelectorAll("a[href]")) {
    try {
      const url = new URL(anchor.getAttribute("href") || "");
      if (!["http:", "https:"].includes(url.protocol) || url.username || url.password) continue;
      if (!links.has(url.href)) links.set(url.href, anchor.textContent?.trim() || url.hostname);
    } catch { /* Fragments and relative paths are internal article links. */ }
  }
  return [...links].map(([url, title]) => ({ url, title }));
}

export function buildInteractiveExplainerPreview(html: string): string {
  // Apply the policy before the preview runtime and author-provided document.
  const policy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; form-action 'none'; base-uri 'none'";
  return `<!doctype html><meta http-equiv="Content-Security-Policy" content="${policy}"><script>${FRAGMENT_NAVIGATION}</script>${html.replace(/^<!doctype html>/i, "")}`;
}
