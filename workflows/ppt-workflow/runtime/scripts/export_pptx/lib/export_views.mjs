// Discover relationships from actual DOM-only view transitions. Data attributes
// identify navigation controls, never a presumed index/id naming convention.
export async function identifyExportViews(page) {
  return page.evaluate(() => {
    const root = document.querySelector('.wrapper') || document.querySelector('.slide') || document.body;
    const visible = node => {
      for (let p = node; p; p = p.parentElement) {
        const css = getComputedStyle(p);
        if (css.display === 'none' || css.visibility === 'hidden' || css.opacity === '0') return false;
      }
      return true;
    };
    const controls = [...root.querySelectorAll('button[data-view],button[data-tab],button[data-panel],[role=tab]')]
      .filter(button => visible(button) && !button.disabled && !button.hasAttribute('aria-controls'));
    if (!controls.length) return;
    const panels = [...root.querySelectorAll('section,[role=tabpanel],[data-panel],[aria-labelledby]')]
      .filter(node => !node.matches('button,aside,[data-el=speaker-notes],[role=note]'));
    const members = new Set(), states = [];
    // Export has no authority to submit forms or follow links. The candidate
    // controls are buttons; suppress their default action while preserving the
    // slide's local event handlers that switch visibility.
    const cancelDefault = event => event.preventDefault();
    root.addEventListener('click', cancelDefault, true);
    try {
      for (const button of controls) {
        const before = new Map(panels.map(panel => [panel, visible(panel)]));
        button.click();
        const after = panels.filter(visible);
        for (const panel of panels) if (before.get(panel) !== visible(panel)) members.add(panel);
        states.push({ button, after });
      }
    } finally { root.removeEventListener('click', cancelDefault, true); }
    // Ignore nested descendants whose visibility merely follows a parent panel.
    const top = [...members].filter(panel => ![...members].some(parent => parent !== panel && parent.contains(panel)));
    let index = 0;
    for (const panel of top) {
      if (!panel.id) {
        do { panel.id = `ppt-export-view-${++index}`; } while (document.querySelectorAll(`#${panel.id}`).length > 1);
      }
      panel.setAttribute('role', 'tabpanel');
    }
    for (const { button, after } of states) {
      const shown = top.filter(panel => after.includes(panel));
      if (shown.length) {
        button.setAttribute('role', 'tab');
        button.setAttribute('aria-controls', shown.map(panel => panel.id).join(' '));
      }
    }
  });
}
