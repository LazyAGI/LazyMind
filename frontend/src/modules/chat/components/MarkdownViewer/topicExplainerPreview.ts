export function isTopicExplainerHtml(code: string): boolean {
  // Inspect only the root tag so preview selection never loads embedded resources.
  const rootTag = /^\s*(?:<!doctype html>\s*)?(<html\b(?:[^>"']|"[^"]*"|'[^']*')*>)/i.exec(code)?.[1];
  if (!rootTag) return false;
  const root = new DOMParser().parseFromString(rootTag, "text/html").documentElement;
  return root.hasAttribute("data-lazymind-topic-explainer") || root.hasAttribute("data-lazymind-technical-explainer");
}

export function getHtmlFilename(code: string) {
  const rawTitle = code.match(/<title\b[^>]*>([^<]+)<\/title>/i)?.[1]?.trim();
  const safeTitle = rawTitle
    ?.replace(/[\\/:*?"<>|]/g, "-")
    .replace(/\s+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-|-$/g, "")
    .slice(0, 80);

  return `${safeTitle || "preview"}.html`;
}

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

// Published chats embed their original reader script. Upgrade its controls inside the iframe.
const LEGACY_READER = String.raw`
document.addEventListener("DOMContentLoaded", () => {
  const menu = document.getElementById("lm-reader-menu");
  const position = menu?.querySelector("summary > #lm-reader-position");
  const article = document.querySelector("main");
  if (!position || !article) return;

  const zh = document.documentElement.lang.toLowerCase().startsWith("zh");
  position.parentElement.textContent = zh ? "目录" : "Contents";
  menu.open = true;
  // The original scroll handler retains the old list and button references.
  // Keep the links themselves so scroll tracking and keyboard focus still work.
  for (const oldButton of menu.querySelectorAll("button[data-reader-disclosure]")) {
    const oldList = oldButton.nextElementSibling;
    if (!oldList) continue;
    const button = oldButton.cloneNode(false);
    const list = oldList.cloneNode(false);
    list.append(...Array.from(oldList.childNodes));
    oldList.replaceWith(list);
    oldButton.replaceWith(button);
    list.hidden = false;
    button.hidden = false;
    button.setAttribute("aria-expanded", "true");
    button.addEventListener("click", () => {
      list.hidden = !list.hidden;
      button.setAttribute("aria-expanded", String(!list.hidden));
    });
  }
  const prose = article.cloneNode(true);
  for (const node of prose.querySelectorAll("script,style,template,nav,button,select,textarea,[hidden],[aria-hidden=true],annotation,svg title,svg desc")) node.remove();
  const walker = document.createTreeWalker(prose, 4);
  const parts = [];
  while (walker.nextNode()) parts.push(walker.currentNode.textContent);
  const text = parts.join(" ");
  const cjk = /[\u3400-\u9fff\u3040-\u30ff\uac00-\ud7af]/g;
  const characters = (text.match(cjk) || []).length;
  const words = (text.replace(cjk, " ").match(/[\p{L}\p{N}]+/gu) || []).length;
  const count = characters + words;
  const minutes = Math.max(1, Math.round(characters / 250 + words / 150));
  const estimate = document.createElement("p");
  estimate.id = "lm-reader-estimate";
  estimate.style.cssText = "margin:0 0 8px;font:13px/1.6 system-ui,sans-serif;color:#435761";
  estimate.textContent = zh ? "本文约" + count + "字，讲解约" + minutes + "分钟"
    : "About " + count + " words · " + minutes + " min talk";
  menu.before(estimate);
}, { once: true });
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

// Older published lessons may constrain body before the reader reserves its sidebar.
const WIDE_READER_STYLE = `<style data-lm-wide-reader>
  @media screen and (min-width: 1180px) {
    body:has(> #lm-reader) { width: auto; max-width: none; margin-inline: 0; padding-inline: 0; }
  }
</style>`;

const THUMBNAIL_STYLE = `<style data-lm-thumbnail>
  #lm-reader { display: none !important; }
  @media (min-width: 1180px) {
    #lm-reader ~ main { margin-inline: auto !important; }
  }
</style>`;

function externalLinkRuntime(nonce: string, hostOrigin: string): string {
  return `
(() => {
  // Keep the capability in this closure, outside the authored document's DOM.
  document.currentScript?.remove();
  const send = window.parent.postMessage.bind(window.parent);
  const host = ${JSON.stringify(hostOrigin)};
  const openLink = (event) => {
    if (!event.isTrusted || event.defaultPrevented || event.button > 1) return;
    const href = event.target?.closest?.("a[href]")?.getAttribute("href")?.trim();
    if (!href || !/^https?:/i.test(href)) return;
    event.preventDefault();
    send({ type: "lazymind-preview-link", nonce: ${JSON.stringify(nonce)}, url: href }, host);
  };
  document.addEventListener("click", openLink);
  document.addEventListener("auxclick", openLink);
})();`;
}

export function buildTopicExplainerPreview(
  html: string, view: "reader" | "thumbnail" = "reader", nonce?: string,
): string {
  // Apply the policy before the preview runtime and author-provided document.
  const policy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; form-action 'none'; base-uri 'none'";
  const legacyReader = html.includes("lm-reader-position") ? LEGACY_READER : "";
  const externalLinks = nonce ? '<script>' + externalLinkRuntime(nonce, window.location.origin) + '</script>' : "";
  return `<!doctype html><meta http-equiv="Content-Security-Policy" content="${policy}">${view === "thumbnail" ? THUMBNAIL_STYLE : WIDE_READER_STYLE}<script>${FRAGMENT_NAVIGATION}${legacyReader}</script>${externalLinks}${html.replace(/^<!doctype html>/i, "")}`;
}
