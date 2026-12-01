(() => {
  'use strict';
  const slides = Array.from(document.querySelectorAll('main > [data-slide]'));
  const get = id => document.getElementById(id);
  function closeDetails(node) {
    if (node) node.open = false;
  }
  let page = 0;
  let step = 0;
  let reading = false;

  function drawGraph(graph) {
    if (!graph.offsetWidth || !matchMedia('(min-width: 701px)').matches) return;
    graph.classList.add('wired');
    const origin = graph.getBoundingClientRect();
    const svg = graph.querySelector('svg');
    const nodes = new Map(Array.from(graph.querySelectorAll('[data-element]'),
      node => [node.dataset.element, node.getBoundingClientRect()]));
    const paths = [];
    for (const node of graph.querySelectorAll('[data-outgoing]')) {
      const box = nodes.get(node.dataset.element);
      for (const key of node.dataset.outgoing.split(' ').filter(Boolean)) {
        const end = nodes.get(key);
        const x1 = box.left + box.width / 2 - origin.left;
        const y1 = box.bottom - origin.top;
        const x2 = end.left + end.width / 2 - origin.left;
        const y2 = end.top - origin.top - 1;
        const mid = (y1 + y2) / 2;
        const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        path.setAttribute('d', `M ${x1} ${y1} C ${x1} ${mid},${x2} ${mid},${x2} ${y2} M ${x2-3} ${y2-4} L ${x2} ${y2} L ${x2+3} ${y2-4}`);
        paths.push(path);
      }
    }
    svg.replaceChildren(...paths);
  }
  function render() {
    document.body.classList.toggle('reading', reading);
    slides.forEach((slide, index) => {
      slide.hidden = !reading && page !== index;
      const steps = Array.from(slide.querySelectorAll('.steps > li'));
      const selected = !reading && page === index ? steps[step] : undefined;
      const targets = new Set(selected ? selected.dataset.targets.split(' ') : []);
      steps.forEach((line, n) => {
        line.hidden = !reading && n !== step;
        if (line === selected) line.setAttribute('aria-current', 'step');
        else line.removeAttribute('aria-current');
      });
      slide.querySelectorAll('[data-element]').forEach(node => {
        node.classList.toggle('highlighted', targets.has(node.dataset.element));
      });
      if (index === page) {
        slide.dataset.step = String(step);
        get('step').disabled = step + 1 >= steps.length;
        get('step').textContent = steps.length ? '下一步 · ' + (step + 1) + '/' + steps.length : '下一步';
      }
      if (!slide.hidden) slide.querySelectorAll('[data-graph]').forEach(drawGraph);
    });
    get('page-count').textContent = (page + 1) + ' / ' + slides.length;
    get('prev').disabled = page === 0;
    get('next').disabled = page + 1 === slides.length;
    get('mode').setAttribute('aria-pressed', String(reading));
    get('mode').textContent = reading ? '返回演示' : '会后阅读';
    document.querySelector('nav').hidden = reading;
  }
  function turn(offset) {
    const next = Math.max(0, Math.min(slides.length - 1, page + offset));
    if (next === page) return;
    closeDetails(slides[page].querySelector('[data-speaker-notes]'));
    closeDetails(get('appendix'));
    page = next;
    step = 0;
    render();
    window.scrollTo(0, 0);
  }
  function advance() {
    if (get('step').disabled) return;
    step++;
    render();
    if (matchMedia('(max-width: 700px)').matches) {
      slides[page].querySelector('[aria-current="step"]')?.scrollIntoView({block: 'start'});
    }
  }
  get('prev').addEventListener('click', () => turn(-1));
  get('next').addEventListener('click', () => turn(1));
  get('step').addEventListener('click', advance);
  get('reset').addEventListener('click', () => {
    step = 0;
    closeDetails(slides[page].querySelector('[data-speaker-notes]'));
    closeDetails(get('appendix'));
    render();
    if (matchMedia('(max-width: 700px)').matches) window.scrollTo(0, 0);
  });
  get('mode').addEventListener('click', () => {
    reading = !reading;
    render();
    if (!reading) {
      closeDetails(get('appendix'));
      slides.forEach(slide => closeDetails(slide.querySelector('[data-speaker-notes]')));
      window.scrollTo(0, 0);
    }
  });
  document.addEventListener('keydown', event => {
    if (reading || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey ||
        event.target.matches('input,textarea,select,[contenteditable="true"]')) return;
    if (event.key === 'ArrowRight') turn(1);
    else if (event.key === 'ArrowLeft') turn(-1);
    else if (event.code === 'Space' && !event.target.closest('button,summary,a')) advance();
    else return;
    event.preventDefault();
  });
  const resize = new ResizeObserver(entries => entries.forEach(entry => drawGraph(entry.target)));
  document.querySelectorAll('[data-graph]').forEach(graph => resize.observe(graph));
  render();
  document.documentElement.dataset.deckReady = 'true';
})();
