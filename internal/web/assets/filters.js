// The filter bar: drawer, active chips, date presets and searchable pickers.

import { escapeHtml, dashdRefreshers } from './util.js';
import { dashdGo } from './links.js';

export function setupFilters() {
    // Filter drawer toggle
    const filterToggle = document.getElementById('filter-toggle');
    const filterPanel = document.getElementById('filter-panel');
    if (filterToggle && filterPanel && filterToggle.addEventListener) {
        filterToggle.addEventListener('click', () => {
            const collapsed = filterPanel.classList.toggle('is-collapsed');
            filterToggle.setAttribute('aria-expanded', collapsed ? 'false' : 'true');
        });
    }

    // Active filter chips + badge
    const chipsEl = document.getElementById('active-filter-chips');
    const badgeEl = document.getElementById('filter-badge');
    function paintFilterState() {
        const params = typeof location !== 'undefined'
            ? new URLSearchParams(location.search)
            : new URLSearchParams();
        const activeEntries = [];
        [
            ['model', 'Model'],
            ['agent', 'Program'],
            ['project', 'Project'],
            ['machine', 'Machine'],
            ['tag', 'Tag'],
            ['date_from', 'From'],
            ['date_to', 'To'],
        ].forEach(([key, label]) => {
            params.getAll(key).forEach(val => {
                if (val) activeEntries.push({ key, label, val });
            });
        });
        if (params.get('unpriced') === '1' || params.get('unpriced') === 'true') {
            activeEntries.push({ key: 'unpriced', label: 'Status', val: 'unpriced' });
        }

        if (badgeEl) {
            badgeEl.textContent = String(activeEntries.length);
            badgeEl.hidden = activeEntries.length === 0;
        }

        if (chipsEl) {
            chipsEl.innerHTML = !activeEntries.length ? '' : activeEntries.map(e =>
                `<span class="filter-chip">${escapeHtml(e.label)}: <strong>${escapeHtml(e.val)}</strong>` +
                `<button type="button" data-remove-filter-key="${escapeHtml(e.key)}" data-remove-filter-val="${escapeHtml(e.val)}" aria-label="Remove ${escapeHtml(e.label)} filter">&times;</button></span>`
            ).join('') + '<a href="/?range=all" class="clear-link">Clear all</a>';

        }
        const rangeEl = document.getElementById('filter-range');
        if (rangeEl) rangeEl.value = params.get('range') || '';
        const hasDates = !!(params.get('date_from') || params.get('date_to'));
        const currentRange = hasDates ? '' : (params.get('range') || 'all');
        if (document.querySelectorAll) {
            document.querySelectorAll('[data-date-preset]').forEach(btn => {
                btn.classList.toggle('is-active', btn.dataset.datePreset === currentRange);
            });
        }
    }
    paintFilterState();
    dashdRefreshers.push(paintFilterState);
    if (chipsEl && chipsEl.addEventListener) {
        chipsEl.addEventListener('click', event => {
            const btn = event.target.closest('[data-remove-filter-key]');
            if (!btn) return;
            const key = btn.dataset.removeFilterKey;
            const val = btn.dataset.removeFilterVal;
            const next = new URLSearchParams(location.search);
            const kept = next.getAll(key).filter(v => v !== val);
            next.delete(key);
            kept.forEach(v => next.append(key, v));
            const qs = next.toString();
            dashdGo(qs ? '/?' + qs : '/?range=all');
        });
    }

    // Quick date presets
    const dateFromEl = document.getElementById('date_from');
    const dateToEl = document.getElementById('date_to');
    const filterForm = document.getElementById('filter-form');
    if (document.querySelectorAll) {
        const rangeEl = document.getElementById('filter-range');
        document.querySelectorAll('[data-date-preset]').forEach(btn => {
            const p = btn.dataset.datePreset;
            btn.addEventListener('click', () => {
                if (!dateFromEl || !dateToEl || !filterForm || !rangeEl) return;
                dateFromEl.value = '';
                dateToEl.value = '';
                rangeEl.value = p;
                // Remembered for the next bare visit.
                document.cookie = 'dashd_range=' + p + ';path=/;max-age=31536000;SameSite=Lax';
                if (filterForm.requestSubmit) filterForm.requestSubmit(); else filterForm.submit();
            });
        });
    }

    // Enhance multi-select filter <select> elements with searchable checkbox popovers
    if (typeof document.createElement === 'function') {
        ['model', 'agent', 'project', 'machine', 'tag'].forEach(id => {
            const sel = document.getElementById(id);
            if (!sel || !sel.options || !sel.parentNode || !sel.parentNode.insertBefore) return;
            const opts = Array.from(sel.options);
            if (!opts.length) return;

            sel.classList.add('sr-only-select');
            const details = document.createElement('details');
            details.className = 'multi-picker';

            const summary = document.createElement('summary');
            const updateSummary = () => {
                const count = opts.filter(o => o.selected).length;
                summary.textContent = count > 0 ? count + ' selected' : 'Any (' + opts.length + ')';
            };
            updateSummary();
            details.appendChild(summary);
            dashdRefreshers.push(() => {
                details.removeAttribute('open');
                list.querySelectorAll('input').forEach((cb, i) => { cb.checked = !!opts[i].selected; });
                updateSummary();
            });

            const menu = document.createElement('div');
            menu.className = 'multi-picker-menu';
            const search = document.createElement('input');
            search.type = 'search';
            search.className = 'multi-picker-search';
            search.placeholder = 'Search...';
            menu.appendChild(search);

            const list = document.createElement('div');
            list.className = 'multi-picker-list';
            const rows = opts.map(opt => {
                const label = document.createElement('label');
                label.className = 'multi-picker-item';
                const cb = document.createElement('input');
                cb.type = 'checkbox';
                cb.checked = !!opt.selected;
                cb.addEventListener('change', () => {
                    opt.selected = cb.checked;
                    updateSummary();
                });
                const span = document.createElement('span');
                span.textContent = opt.textContent || opt.value;
                label.appendChild(cb);
                label.appendChild(span);
                list.appendChild(label);
                return { label, text: String(opt.value || '').toLowerCase() };
            });

            search.addEventListener('input', () => {
                const q = search.value.trim().toLowerCase();
                rows.forEach(r => {
                    r.label.style.display = (!q || r.text.includes(q)) ? '' : 'none';
                });
            });

            menu.appendChild(list);
            details.appendChild(menu);
            sel.parentNode.insertBefore(details, sel.nextSibling);
        });
    }
}
