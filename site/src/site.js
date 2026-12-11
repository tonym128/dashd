// Copy buttons and the CLI flag filter. Everything works without this file.
document.addEventListener('click', e => {
  const b = e.target.closest('.copy');
  if (!b) return;
  const code = b.parentElement.querySelector('code');
  if (!code || !navigator.clipboard) return;
  navigator.clipboard.writeText(code.textContent.trim()).then(() => {
    const was = b.textContent;
    b.textContent = 'Copied';
    setTimeout(() => { b.textContent = was; }, 1600);
  });
});

const filter = document.getElementById('flag-filter');
if (filter) {
  const rows = [...document.querySelectorAll('#flags tbody tr')];
  const count = document.getElementById('flag-count');
  filter.hidden = false;
  filter.addEventListener('input', () => {
    const q = filter.value.trim().toLowerCase();
    let shown = 0;
    rows.forEach(r => {
      const hit = !q || r.textContent.toLowerCase().includes(q);
      r.hidden = !hit;
      if (hit) shown++;
    });
    if (count) count.textContent = q ? `${shown} of ${rows.length} flags match.` : '';
  });
}
