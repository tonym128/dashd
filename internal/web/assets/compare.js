// The Compare view: machines, projects or developers side by side.
//
// What is compared lives in the query string (?compare=machine&with=a&with=b),
// so the view can be linked, saved and stepped back to. With no with= the server
// picks the costliest; an empty one means nothing is chosen.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { displayNameFromPath, formatCompactNumber, formatFullNumber } from './format.js';
import { currentFilterParams, dayLink, filterLink } from './links.js';

const COMPARE_NOUNS = {
    machine: ['machine', 'machines'],
    project: ['project', 'projects'],
    developer: ['developer', 'developers'],
};
const COMPARE_TOPS = { model: 'Top models', project: 'Top projects', agent: 'Top agents', machine: 'Top machines' };
const COMPARE_DAYS = 14;
// chosen is null until something is picked, while the server chooses.
const compareState = { by: 'machine', chosen: null, allDays: false };
let compareDoc = null;
let compareRequest = 0;

function readCompareUrl() {
    const q = new URLSearchParams((typeof location !== 'undefined' && location.search) || '');
    const by = q.get('compare');
    const select = document.getElementById('compare-by');
    // Developers are only offered on a server that has them.
    const offered = select && [...select.options].some(o => o.value === by);
    compareState.by = offered ? by : 'machine';
    compareState.chosen = q.has('with') && (offered || !by) ? q.getAll('with').filter(v => v !== '') : null;
    if (select) select.value = compareState.by;
}

function writeCompareUrl() {
    if (typeof history === 'undefined' || !history.replaceState) return;
    const q = new URLSearchParams(location.search);
    // view= would bring the reader back to that tab at the next filter.
    ['compare', 'with', 'view'].forEach(k => q.delete(k));
    q.set('compare', compareState.by);
    if (compareState.chosen) (compareState.chosen.length ? compareState.chosen : ['']).forEach(k => q.append('with', k));
    history.replaceState(null, '', '/?' + q.toString() + (location.hash || ''));
}

export async function loadCompare() {
    const note = document.getElementById('compare-note');
    const table = document.getElementById('compare-table');
    if (!note || !table) return;
    const params = currentFilterParams();
    params.set('by', compareState.by);
    if (compareState.chosen) (compareState.chosen.length ? compareState.chosen : ['']).forEach(k => params.append('with', k));
    const id = ++compareRequest;
    try {
        const resp = await fetch('/api/compare?' + params.toString(), { headers: { 'Accept': 'application/json' } });
        if (resp.status === 403 && compareState.chosen && id === compareRequest) {
            // A link may name a developer this reader may not see. Fall back to
            // the ones they may, or there would be nothing here to untick.
            compareState.chosen = null;
            writeCompareUrl();
            await loadCompare();
            note.textContent = 'That comparison includes private usage, so this is another one. ' + note.textContent;
            return;
        }
        if (!resp.ok) throw new Error((await resp.text()).trim() || ('status ' + resp.status));
        const doc = await resp.json();
        // A slower answer to an earlier choice must not replace a later one.
        if (id !== compareRequest) return;
        compareDoc = doc;
    } catch (err) {
        if (id !== compareRequest) return;
        compareDoc = null;
        table.hidden = true;
        note.textContent = 'Could not compare: ' + (err && err.message || err);
        return;
    }
    renderCompare();
}

function compareName(by, key) {
    return by === 'project' ? displayNameFromPath(key) : key;
}

function compareNote(doc) {
    const [one, many] = COMPARE_NOUNS[doc.by];
    const shown = (doc.entries || []).length;
    const usable = (doc.options || []).length;
    const parts = [];
    if (!usable && !shown) parts.push(`No ${one} usage in this view.`);
    else if (usable <= 1 && shown <= 1) parts.push(`Only one ${one} has usage in this view, so there is nothing to compare it with yet. Try a wider range.`);
    else if (shown < 2) parts.push(`Choose ${shown ? 'another ' + one : 'two or more ' + many} to compare.`);
    else parts.push(`Percentages beside a figure are against ${compareName(doc.by, doc.entries[0].key)}, the first column.`);
    if (doc.private) {
        const n = doc.private.developers || 0;
        parts.push(`${n} developer${n === 1 ? ' keeps' : 's keep'} their usage private and cannot be compared.`);
    }
    return parts.join(' ');
}

// How a figure compares with the first column's, in words rather than colour.
function compareDelta(value, base) {
    const v = Number(value) || 0;
    const b = Number(base) || 0;
    if (!b) return '';
    const ratio = v / b;
    const text = ratio >= 10 ? `${ratio.toFixed(0)}×` : `${ratio >= 1 ? '+' : '−'}${Math.abs((ratio - 1) * 100).toFixed(0)}%`;
    return ` <span class="compare-delta">${text}</span>`;
}

function renderCompareTable(doc) {
    const entries = doc.entries;
    const [one] = COMPARE_NOUNS[doc.by];
    const cells = fn => entries.map((e, i) => `<td class="numeric">${fn(e, i)}</td>`).join('');
    const row = (label, fn) => `<tr><th scope="row">${escapeHtml(label)}</th>${cells(fn)}</tr>`;
    const figure = (label, field, fmt, full) => row(label, (e, i) =>
        `<span title="${escapeHtml(full(e[field]))}">${fmt(e[field])}</span>${i && e.calls ? compareDelta(e[field], entries[0][field]) : ''}`);
    const pct = v => `${(Number(v) || 0).toFixed(1)}%`;

    const head = entries.map(e => {
        const name = compareName(doc.by, e.key);
        return `<th scope="col" class="numeric"><span class="compare-name">${escapeHtml(name)}</span>` +
            (e.you ? ' <span class="badge">you</span>' : '') +
            ` <button type="button" class="insight-dismiss" data-compare-remove="${escapeHtml(e.key)}" title="Remove from the comparison" aria-label="Remove ${escapeHtml(name)} from the comparison">&times;</button>` +
            (name === e.key ? '' : `<span class="compare-path">${escapeHtml(e.key)}</span>`) + '</th>';
    }).join('');

    const summary = [
        figure('Spend', 'cost_usd', v => formatMoney(v), v => formatMoney(v, 4)),
        row('Share of spend in view', e => pct(e.pct)),
        figure('Calls', 'calls', formatCompactNumber, formatFullNumber),
        figure('Sessions', 'sessions', formatCompactNumber, formatFullNumber),
        figure('Tokens', 'total_tokens', formatCompactNumber, formatFullNumber),
        row('Cache hit rate', e => (e.calls ? pct(e.cache_hit_pct) : '–')),
        figure('Cost per call', 'cost_per_call', v => formatMoney(v, 4), v => formatMoney(v, 6)),
    ];
    if (entries.some(e => e.unpriced)) summary.push(row('Calls with no known price', e => formatFullNumber(e.unpriced)));

    const tops = (doc.top || []).map(dim => `<tr><th scope="row">${COMPARE_TOPS[dim]}</th>` + entries.map(e => {
        const list = (e.top && e.top[dim]) || [];
        if (!list.length) return '<td class="numeric">–</td>';
        return '<td><ol class="compare-top">' + list.map(t => {
            const text = t.name === '' ? '(none)' : compareName(dim, t.name);
            const name = t.name === '' ? text : `<a href="${filterLink(dim, t.name)}" title="Filter to ${escapeHtml(t.name)}">${escapeHtml(text)}</a>`;
            return `<li><span class="compare-top-name">${name}</span><span class="compare-top-cost" title="${formatFullNumber(t.calls)} calls">${formatMoney(t.cost_usd)} <span class="compare-delta">${(Number(t.pct) || 0).toFixed(0)}%</span></span></li>`;
        }).join('') + '</ol></td>';
    }).join('') + '</tr>');

    const days = doc.days || [];
    const from = compareState.allDays ? 0 : Math.max(0, days.length - COMPARE_DAYS);
    // One scale for every column, so bars can be read across as well as down.
    const max = Math.max(0.0001, ...entries.flatMap(e => e.daily.slice(from)));
    const daily = days.slice(from).map((day, i) => `<tr><th scope="row"><a href="${dayLink(day)}" title="Show only this day">${escapeHtml(day)}</a></th>` +
        cells(e => {
            const cost = Number(e.daily[from + i]) || 0;
            return `<span class="compare-day"><span class="compare-bar" aria-hidden="true"><span data-w="${(cost / max * 100).toFixed(1)}%"></span></span><span>${formatMoney(cost)}</span></span>`;
        }) + '</tr>');
    const span = entries.length + 1;
    const toggle = days.length > COMPARE_DAYS
        ? ` <button type="button" class="copy-btn" data-compare-days>${compareState.allDays ? `Show last ${COMPARE_DAYS}` : `Show all ${days.length} days`}</button>` : '';
    const group = (label, rows, extra = '') => rows.length
        ? `<tbody><tr class="compare-group"><th scope="rowgroup" colspan="${span}">${label}${extra}</th></tr>${rows.join('')}</tbody>` : '';

    return `<caption class="visually-hidden">Usage side by side, one ${one} per column</caption>` +
        `<thead><tr><th scope="col">Figure</th>${head}</tr></thead>` +
        group('Totals', summary) + group('Where it went', tops) + group('Spend per day', daily, toggle);
}

function renderCompareOptions(doc) {
    const [one, many] = COMPARE_NOUNS[doc.by];
    const chosen = doc.entries.map(e => e.key);
    const options = doc.options.slice();
    // A choice with no usage in this view is still a choice that can be undone.
    chosen.filter(k => !options.some(o => o.key === k)).forEach(key => options.push({ key, cost_usd: 0 }));
    const summary = document.getElementById('compare-summary');
    if (summary) summary.textContent = `Choose ${many} (${chosen.length} of ${options.length})`;
    const list = document.getElementById('compare-options');
    if (!list) return;
    const signature = JSON.stringify([doc.by, options]);
    // Redrawn only when the choices differ, so ticking a box keeps its focus.
    if (list.dataset.signature !== signature) {
        list.dataset.signature = signature;
        list.innerHTML = options.length ? options.map(o => `
            <label class="multi-picker-item"><input type="checkbox" value="${escapeHtml(o.key)}">
                <span class="compare-option">${escapeHtml(o.key)}${o.you ? ' <span class="badge">you</span>' : ''}</span>
                <span class="compare-delta">${formatMoney(o.cost_usd)}</span></label>`).join('')
            : `<span class="muted">No ${one} usage in this view.</span>`;
        filterCompareOptions();
    }
    const full = chosen.length >= doc.max;
    list.querySelectorAll('input').forEach(cb => {
        cb.checked = chosen.includes(cb.value);
        cb.disabled = full && !cb.checked;
        cb.title = cb.disabled ? `At most ${doc.max} at a time` : '';
    });
}

function filterCompareOptions() {
    const list = document.getElementById('compare-options');
    const search = document.getElementById('compare-search');
    if (!list || !search) return;
    const q = search.value.trim().toLowerCase();
    list.querySelectorAll('label').forEach(l => { l.hidden = !!q && !l.textContent.toLowerCase().includes(q); });
}

function renderCompare() {
    const table = document.getElementById('compare-table');
    const note = document.getElementById('compare-note');
    if (!compareDoc || !table || !note) return;
    const period = document.getElementById('compare-period');
    if (period) period.textContent = compareDoc.from || compareDoc.to ? `${compareDoc.from || 'start'} – ${compareDoc.to || 'now'}` : 'all time';
    note.textContent = compareNote(compareDoc);
    renderCompareOptions(compareDoc);
    table.hidden = !compareDoc.entries.length;
    table.innerHTML = compareDoc.entries.length ? renderCompareTable(compareDoc) : '';
}

// A change starts from what is on screen, which the server may have chosen.
function chooseCompared(key, on) {
    const now = compareState.chosen || (compareDoc ? compareDoc.entries.map(e => e.key) : []);
    compareState.chosen = now.filter(k => k !== key).concat(on ? [key] : []);
    writeCompareUrl();
    loadCompare();
}

function compareAnother(by) {
    if (by !== compareState.by) {
        compareState.chosen = null;
        compareDoc = null;
    }
    compareState.by = by;
    const search = document.getElementById('compare-search');
    if (search) search.value = '';
    const select = document.getElementById('compare-by');
    if (select) select.value = by;
    writeCompareUrl();
}

export function setupCompare() {
    const select = document.getElementById('compare-by');
    const table = document.getElementById('compare-table');
    if (!select || !table || !select.addEventListener) return;
    readCompareUrl();
    select.addEventListener('change', () => { compareAnother(select.value); loadCompare(); });
    document.getElementById('compare-search')?.addEventListener('input', filterCompareOptions);
    document.getElementById('compare-options')?.addEventListener('change', event => chooseCompared(event.target.value, event.target.checked));
    table.addEventListener('click', event => {
        const remove = event.target.closest('[data-compare-remove]');
        if (remove) {
            chooseCompared(remove.dataset.compareRemove, false);
            // Its button is about to go, and focus with it.
            document.getElementById('compare-summary')?.focus();
        } else if (event.target.closest('[data-compare-days]')) {
            compareState.allDays = !compareState.allDays;
            renderCompare();
            table.querySelector('[data-compare-days]')?.focus();
        }
    });
    // "Compare side by side" on the tables this view lines up.
    document.addEventListener('click', event => {
        const btn = event.target.closest('[data-compare-by]');
        if (!btn) return;
        compareAnother(btn.dataset.compareBy);
        window.dashdSetView('compare');
        window.scrollTo(0, 0);
        document.getElementById('compare-summary')?.focus();
    });
    dashdRefreshers.push(() => {
        readCompareUrl();
        const section = document.getElementById('compare-section');
        if (!section || !section.classList || section.classList.contains('is-hidden')) return;
        // Filtering drops the hash; put it back so the address still opens here.
        const tab = document.getElementById('tab-compare');
        if (!location.hash && tab && tab.getAttribute('aria-selected') === 'true') history.replaceState(null, '', '#compare');
        loadCompare();
    });
}
