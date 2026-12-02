document.addEventListener('click', event => {
  const button = event.target.closest('.lm-basic [data-formula]');
  if (!button) return;
  const figure = button.closest('.lm-basic');
  const {i, j} = button.closest('td').dataset;
  for (const cell of figure.querySelectorAll('td')) {
    const role = cell.closest('table').dataset.grid;
    const sameRow = cell.dataset.i === i;
    const sameColumn = cell.dataset.j === j;
    const selected = role === 'a' ? sameRow : role === 'b' ? sameColumn : sameRow && sameColumn;
    cell.classList.toggle('lm-selected', selected);
    cell.querySelector('button')?.setAttribute('aria-pressed', String(selected));
  }
  figure.querySelector('[data-calculation]').textContent = button.dataset.formula;
});

document.addEventListener('change', event => {
  if (!event.target.matches('.lm-trace select')) return;
  const option = event.target.selectedOptions[0];
  const figure = event.target.closest('figure');
  for (const node of figure.querySelectorAll('[data-edge], [data-node], [data-edge-label]')) {
    const related = node.dataset.node === option.dataset.source || node.dataset.node === option.dataset.target;
    const active = node.hasAttribute('data-node') ? related : (node.dataset.edge || node.dataset.edgeLabel) === option.value;
    node.classList.toggle('lm-trace-muted', Boolean(option.value) && !active);
  }
});

document.addEventListener('click', event => {
  const button = event.target.closest('.lm-event button');
  if (!button) return;
  const row = button.closest('[data-event]');
  const active = button.getAttribute('aria-pressed') === 'false';
  const parents = JSON.parse(row.dataset.after);
  for (const other of row.closest('.lm-basic').querySelectorAll('[data-event]')) {
    other.classList.toggle('lm-parent', active && parents.includes(other.dataset.event));
    other.querySelector('button').setAttribute('aria-pressed', String(active && other === row));
  }
});
