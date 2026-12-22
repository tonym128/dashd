// Shared by every table drawn from data: the empty row, sorting, sortable headings.
// Tables whose rows are already on the page are sorted by tables.js instead.

import { escapeHtml } from './util.js';

// An empty tbody is indistinguishable from one that failed to render, and on a
// machine whose logs dashd cannot read every table is empty. That reader must
// not conclude there was no usage, so the row says what it means instead.
export function emptyRow(columns, message) {
    let reset = '';
    if (typeof window !== 'undefined' && window.filterState) {
        const f = window.filterState;
        const hasFilter = (f.models && f.models.length) ||
            (f.agents && f.agents.length) ||
            (f.projects && f.projects.length) ||
            (f.machines && f.machines.length) ||
            (typeof location !== 'undefined' && /date_|range=(?!all)/.test(location.search));
        if (hasFilter) {
            reset = ' <a href="/?range=all" class="clear-link">Show everything</a>';
        }
    }
    return '<tr><td colspan="' + columns + '" class="empty-row">' +
        escapeHtml(message) + reset + '</td></tr>';
}

// Column sort.
//
// Values are compared numerically whenever both sides parse as numbers, which
// is not a nicety: comparing them as text puts "1000" before "900", and every
// token count past six digits sorts as a string. Ties fall back to the row's
// original position, so equal values keep a stable order rather than shuffling
// between renders.
function compareValues(a, b) {
    const aNum = a !== null && a !== undefined && a !== '' && Number.isFinite(Number(a));
    const bNum = b !== null && b !== undefined && b !== '' && Number.isFinite(Number(b));
    if (aNum && bNum) {
        const na = Number(a);
        const nb = Number(b);
        return na < nb ? -1 : na > nb ? 1 : 0;
    }
    const sa = String(a == null ? '' : a).toLowerCase();
    const sb = String(b == null ? '' : b).toLowerCase();
    if (sa < sb) return -1;
    if (sa > sb) return 1;
    return 0;
}

export function sortData(data, sort, accessor) {
    const get = accessor || (row => row[sort.field]);
    return data
        .map((row, idx) => ({row, idx, key: get(row)}))
        .sort((a, b) => {
            const cmp = compareValues(a.key, b.key);
            if (cmp !== 0) return sort.asc ? cmp : -cmp;
            return a.idx - b.idx;
        })
        .map(entry => entry.row);
}

// Columns that read as ascending-first: names and dates. Everything else is a
// magnitude, where the useful first click is "largest first".
const ASCENDING_FIRST = new Set(['name', 'project', 'start']);

export function setupSorting(tableId, sortState, renderFn) {
    document.querySelectorAll(`#${tableId} th[data-sort]`).forEach(th => {
        const field = th.dataset.sort;
        const activate = () => {
            if (sortState.field === field) {
                sortState.asc = !sortState.asc;
            } else {
                sortState.field = field;
                sortState.asc = ASCENDING_FIRST.has(field);
            }
            updateSortIcons(tableId, sortState);
            renderFn();
        };
        // The control is a real <button> inside the heading rather than the
        // heading itself. Putting role="button" on a <th> overwrites its
        // implicit columnheader role, which cost every table on the page its
        // column headers to a screen reader, and made aria-sort invalid so the
        // sort state stopped being announced. The button is focusable and
        // operable by keyboard natively, so the tabindex and keydown handler
        // the old markup needed are no longer needed either.
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'sort-btn';
        btn.innerHTML = th.innerHTML;
        th.innerHTML = '';
        th.appendChild(btn);
        btn.addEventListener('click', activate);
    });
}

export function updateSortIcons(tableId, sortState) {
    document.querySelectorAll(`#${tableId} th`).forEach(th => {
        const field = th.dataset.sort;
        const icon = th.querySelector('.sort-icon');
        if (!icon) return;
        if (field === sortState.field) {
            th.classList.add('sorted');
            icon.textContent = sortState.asc ? '▲' : '▼';
            th.setAttribute('aria-sort', sortState.asc ? 'ascending' : 'descending');
            th.title = 'Sorted ' + (sortState.asc ? 'ascending' : 'descending') +
                '; click to reverse';
        } else {
            th.classList.remove('sorted');
            icon.textContent = '▼';
            th.setAttribute('aria-sort', 'none');
            th.title = 'Sort by this column';
        }
    });
}
