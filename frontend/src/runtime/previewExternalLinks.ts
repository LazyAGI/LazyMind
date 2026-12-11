import { externalWebURL, openExternalUrl } from "./externalNavigation";

const explicitNavigation = /^(?:[a-z][a-z\d+.-]*:|[/\\]{2})/i;
const webNavigation = /^(?:https?:)?\/\/(?![/\\])/i;

export function isPreviewExplicitNavigation(href: string): boolean {
  return explicitNavigation.test(href);
}

export function previewExternalWebURL(href: string): string | undefined {
  return webNavigation.test(href) && !href.includes("\\") ? externalWebURL(href) : undefined;
}

export function previewExternalLinks(html: string): { url: string; title: string }[] {
  // Parse into an inert template so collecting links does not load authored assets.
  const template = document.createElement("template");
  template.innerHTML = html;
  const links = new Map<string, string>();
  for (const anchor of template.content.querySelectorAll("a[href]")) {
    const url = previewExternalWebURL(anchor.getAttribute("href")?.trim() ?? "");
    if (url && !links.has(url)) links.set(url, anchor.textContent?.trim() || new URL(url).hostname);
  }
  return [...links].map(([url, title]) => ({ url, title }));
}

export function createPreviewNavigationNonce(): string {
  return Array.from(crypto.getRandomValues(new Uint32Array(4)),
    word => word.toString(16).padStart(8, "0")).join("");
}

export function listenForSandboxPreviewLinks(
  nonce: string,
  links: { url: string }[],
  activeFrames: () => (Window | null | undefined)[],
): () => void {
  const allowed = new Set(links.map(link => link.url));
  const onMessage = (event: MessageEvent) => {
    const { type, nonce: token, url } = event.data ?? {};
    if (event.origin !== "null" || !event.source || !activeFrames().includes(event.source as Window) ||
        type !== "lazymind-preview-link" || token !== nonce || typeof url !== "string") return;
    const href = previewExternalWebURL(url);
    if (href && allowed.has(href)) void openExternalUrl(href);
  };
  window.addEventListener("message", onMessage);
  return () => window.removeEventListener("message", onMessage);
}

export function sandboxPreviewExternalLinkScript(nonce: string): string {
  return `<script>
(() => {
  // Keep the capability in this closure, outside the authored document's DOM.
  document.currentScript?.remove();
  const send = window.parent.postMessage.bind(window.parent);
  const host = ${JSON.stringify(window.location.origin)};
  const explicitNavigation = ${explicitNavigation};
  const webNavigation = ${webNavigation};
  const openLink = (event) => {
    const supportedButton = event.type === "click" ? 0 : 1;
    if (!event.isTrusted || event.defaultPrevented || event.button !== supportedButton) return;
    const href = event.target?.closest?.("a[href]")?.getAttribute("href")?.trim();
    if (!href || !explicitNavigation.test(href)) return;
    event.preventDefault();
    if (!webNavigation.test(href)) return;
    send({ type: "lazymind-preview-link", nonce: ${JSON.stringify(nonce)}, url: href }, host);
  };
  document.addEventListener("click", openLink);
  document.addEventListener("auxclick", openLink);
})();</script>`;
}

export const previewFragmentNavigation = `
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
