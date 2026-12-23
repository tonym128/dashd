// When usage happens: hour of day by weekday, over the page's filters.
//
// The server buckets the hours, in its own timezone, and works out the
// averages; this only draws them. The grid is a real table whose every cell
// says its figures in words, so colour is never the only way to read it.

import { currency, escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { formatCompactNumber, formatFullNumber, trimOneDecimal } from './format.js';
import { currentFilterParams } from './links.js';

const HEAT_LEVELS = 5;
// Below this width 24 columns do not fit, so hours run down the page instead.
const HEAT_NARROW = '(max-width: 1160px)';
const heatState = { metric: 'cost', per: 'total', row: 0, col: 0 };

const HEAT_METRICS = {
    cost: { key: 'cost_usd', short: heatMoney, unit: currency.symbol },
    calls: { key: 'calls', short: heatCount, unit: '' },
    tokens: { key: 'total_tokens', short: heatCount, unit: '' },
};

// Figures short enough for a cell on a phone, whatever font it has: at most
// three digits and a point or a suffix. Cells carry no currency for the same reason;
// the scale under them does. A small amount never reads as nothing.
function heatShort(v) {
    let n = v;
    let suffix = '';
    for (const next of ['k', 'M', 'B', 'T']) {
        if (n < 999.5) break;
        n /= 1000;
        suffix = next;
    }
    return (n < 9.95 ? trimOneDecimal(n) : String(Math.round(n))) + suffix;
}

function heatMoney(usd) {
    const v = usd * currency.rate;
    if (currency.noCents) return v > 0 && v < 0.5 ? '<1' : v < 999.5 ? String(Math.round(v)) : heatShort(v);
    if (v > 0 && v < 0.01) return /[$€]$/.test(currency.symbol) ? '<1¢' : '<.01';
    return v < 9.995 ? v.toFixed(2) : heatShort(v);
}

function heatCount(v) {
    return v > 0 && v < 0.05 ? '<0.1' : heatShort(v);
}

function heatKey(metric, v) {
    const text = metric.short(v);
    return text.startsWith('<') ? text : metric.unit + text;
}

function heatFigures(f) {
    return formatMoney(f.cost_usd, f.cost_usd > 0 && f.cost_usd < 1 ? 4 : 2) + ', ' +
        (f.calls % 1 ? trimOneDecimal(f.calls) : formatFullNumber(f.calls)) + ' calls, ' +
        formatCompactNumber(f.total_tokens) + ' tokens';
}

const heatPlural = (n, word) => n + ' ' + word + (n === 1 ? '' : 's');
const heatHourName = h => String(h).padStart(2, '0') + ':00';

// Everything a cell stands for, in words.
function heatLabel(name, weekday, times, cell) {
    if (!times) return name + ': not in this range';
    if (!cell.total.calls) return name + ': no calls on ' + heatPlural(times, weekday);
    return name + ': ' + heatFigures(cell.total) + ' in total; ' +
        heatFigures(cell.average) + ' on average over ' + heatPlural(times, weekday);
}

// The grid as rows of cells, turned on its side for a narrow page.
function heatRows(doc, narrow) {
    const rows = [[narrow ? { head: 'Hr', title: 'Hour' } : { head: 'Day' }]];
    for (let h = 0; h < 24; h++) {
        rows[0].push({ head: String(h).padStart(2, '0'), title: heatHourName(h) + ' to ' + heatHourName(h + 1) });
    }
    rows[0].push({ head: 'All', title: 'All day' });
    doc.weekdays.forEach(d => {
        const row = [{ head: d.weekday.slice(0, 3), title: d.weekday }];
        d.hours.forEach(h => row.push({
            cell: h, times: h.occurrences,
            label: heatLabel(d.weekday + ' ' + heatHourName(h.hour) + '–' + heatHourName(h.hour + 1), d.weekday, h.occurrences, h),
        }));
        row.push({ cell: d, times: d.days, sum: true, label: heatLabel(d.weekday + ', all day', d.weekday, d.days, d) });
        rows.push(row);
    });
    return narrow ? rows[0].map((_, i) => rows.map(r => r[i])) : rows;
}

function heatTable(doc, narrow) {
    const metric = HEAT_METRICS[heatState.metric];
    const value = c => (c[heatState.per] ? c[heatState.per][metric.key] : 0);
    const max = Math.max(0, ...doc.weekdays.flatMap(d => d.hours.map(value)));
    const level = v => (v > 0 && max > 0 ? Math.min(HEAT_LEVELS, Math.max(1, Math.ceil(v / max * HEAT_LEVELS))) : 0);
    const rows = heatRows(doc, narrow);
    heatState.row = Math.min(Math.max(heatState.row, 1), rows.length - 1);
    heatState.col = Math.min(Math.max(heatState.col, 1), rows[0].length - 1);

    // No <thead>: tables.js would make every hour a sort button.
    const body = rows.map((row, r) => '<tr>' + row.map((c, i) => {
        if (c.head) {
            return '<th scope="' + (r === 0 ? 'col' : 'row') + '"' +
                (c.title ? ' aria-label="' + escapeHtml(c.title) + '"' : '') + '>' + escapeHtml(c.head) + '</th>';
        }
        const v = value(c.cell);
        const cls = c.sum ? 'heat-sum' : !c.times ? 'heat-na' : 'heat-' + level(v);
        const text = !c.times ? '' : c.cell.total.calls ? metric.short(v) : '·';
        const label = escapeHtml(c.label);
        const tab = r === heatState.row && i === heatState.col ? 0 : -1;
        return '<td class="' + cls + '" data-heat="' + r + ',' + i + '" tabindex="' + tab +
            '" aria-label="' + label + '" title="' + label + '">' + escapeHtml(text) + '</td>';
    }).join('') + '</tr>').join('');

    let key = '';
    for (let l = 1; l <= HEAT_LEVELS && max > 0; l++) {
        key += '<span class="heat-key heat-' + l + '">≤ ' + escapeHtml(heatKey(metric, max * l / HEAT_LEVELS)) + '</span>';
    }
    return '<table class="heat-table" role="grid" aria-readonly="true" aria-labelledby="heatmap-title" aria-describedby="heatmap-note">' +
        '<tbody>' + body + '</tbody></table>' +
        (key ? '<div class="heat-legend" aria-hidden="true">' + key + '</div>' : '');
}

function heatNote(doc) {
    const hours = doc.weekdays.flatMap(d => d.hours.map(h => ({ d, h })));
    const key = HEAT_METRICS[heatState.metric].key;
    const value = x => (x.h[heatState.per] ? x.h[heatState.per][key] : 0);
    const top = hours.reduce((a, b) => (value(b) > value(a) ? b : a));
    let note = 'Hours are in ' + doc.timezone + '.';
    if (value(top) > 0) {
        note = 'Busiest: ' + top.d.weekday + ' ' + heatHourName(top.h.hour) + '–' + heatHourName(top.h.hour + 1) + '. ' + note;
    }
    if (heatState.per === 'average') note += ' Averages divide by how many of that weekday the range holds, quiet ones included.';
    if (doc.unpriced_calls && heatState.metric === 'cost') note += ' ' + heatPlural(doc.unpriced_calls, 'call') + ' with no known price count as $0.';
    if (doc.undated_calls) note += ' ' + heatPlural(doc.undated_calls, 'call') + ' with no timestamp left out.';
    return note;
}

export function setupHeatmap() {
    const grid = document.getElementById('heatmap-grid');
    if (!grid) return;
    const section = document.getElementById('heatmap-section');
    const detail = document.getElementById('heatmap-detail');
    const note = document.getElementById('heatmap-note');
    const badge = document.getElementById('heatmap-range');
    const narrow = typeof window.matchMedia === 'function' ? window.matchMedia(HEAT_NARROW) : null;
    let doc = null;

    try {
        const saved = JSON.parse(localStorage.getItem('dashd:heatmap') || '{}');
        if (Object.keys(HEAT_METRICS).includes(saved.metric)) heatState.metric = saved.metric;
        if (saved.per === 'average') heatState.per = saved.per;
    } catch (_) {}

    function draw() {
        if (!doc) return;
        const focused = grid.contains && grid.contains(document.activeElement);
        grid.innerHTML = heatTable(doc, !!narrow && narrow.matches);
        note.textContent = heatNote(doc);
        badge.textContent = doc.from ? doc.from + ' – ' + doc.to : 'no calls yet';
        detail.textContent = 'Point at a cell, tap it or use the arrow keys for its figures.';
        if (focused) focusCell(heatState.row, heatState.col);
    }

    let request = 0;
    async function load() {
        const id = ++request;
        try {
            const resp = await fetch('/api/heatmap?' + currentFilterParams().toString(), { headers: { 'Accept': 'application/json' } });
            if (!resp.ok) throw new Error((await resp.text()).trim() || 'status ' + resp.status);
            const next = await resp.json();
            // A slower earlier request must not overwrite a newer one.
            if (id !== request) return;
            if (!next.weekdays) throw new Error('unexpected response');
            doc = next;
            draw();
        } catch (err) {
            if (id !== request) return;
            // Figures for another filter must not stay up under this one.
            doc = null;
            grid.innerHTML = '<div class="activity-empty">Could not load the heatmap: ' + escapeHtml(String(err)) + '</div>';
            detail.textContent = note.textContent = badge.textContent = '';
        }
    }

    // Loaded when it is first on screen: it reads every call in the range, and
    // the other views never show it.
    let shown = typeof IntersectionObserver !== 'function';
    const refresh = () => {
        if (shown) { load(); return; }
        // Off screen: forget the old filter's figures, and any on their way.
        request++;
        doc = null;
    };
    if (!shown) {
        new IntersectionObserver(entries => {
            shown = entries[entries.length - 1].isIntersecting;
            if (shown && !doc) load();
        }).observe(section);
    }

    // ---------------------------------------------------------------- controls

    const buttons = Array.from(document.querySelectorAll('[data-heat-metric], [data-heat-per]'));
    const sync = () => buttons.forEach(b => b.setAttribute('aria-pressed',
        String(b.dataset.heatMetric === heatState.metric || b.dataset.heatPer === heatState.per)));
    sync();
    buttons.forEach(b => b.addEventListener('click', () => {
        if (b.dataset.heatMetric) heatState.metric = b.dataset.heatMetric;
        if (b.dataset.heatPer) heatState.per = b.dataset.heatPer;
        try { localStorage.setItem('dashd:heatmap', JSON.stringify({ metric: heatState.metric, per: heatState.per })); } catch (_) {}
        sync();
        // Nothing to redraw after a failure, so a press tries again.
        if (doc) draw(); else load();
    }));

    // One cell is in the tab order; the arrow keys move between them.
    function focusCell(row, col) {
        const next = grid.querySelector('[data-heat="' + row + ',' + col + '"]');
        if (!next) return;
        const old = grid.querySelector('[data-heat][tabindex="0"]');
        if (old) old.setAttribute('tabindex', '-1');
        next.setAttribute('tabindex', '0');
        heatState.row = row;
        heatState.col = col;
        next.focus();
    }
    const describe = e => {
        const cell = e.target.closest('[data-heat]');
        if (cell) detail.textContent = cell.getAttribute('aria-label');
        return cell;
    };
    grid.addEventListener('mouseover', describe);
    grid.addEventListener('focusin', describe);
    grid.addEventListener('click', e => {
        const cell = describe(e);
        if (cell) focusCell(...cell.dataset.heat.split(',').map(Number));
    });
    grid.addEventListener('keydown', e => {
        const cell = e.target.closest('[data-heat]');
        if (!cell || e.altKey || e.ctrlKey || e.metaKey) return;
        const [row, col] = cell.dataset.heat.split(',').map(Number);
        const to = {
            ArrowLeft: [row, col - 1], ArrowRight: [row, col + 1],
            ArrowUp: [row - 1, col], ArrowDown: [row + 1, col],
            Home: [row, 1], End: [row, cell.parentNode.cells.length - 1],
        }[e.key];
        if (!to) return;
        e.preventDefault();
        focusCell(...to);
    });
    if (narrow && narrow.addEventListener) {
        narrow.addEventListener('change', () => {
            [heatState.row, heatState.col] = [heatState.col, heatState.row];
            draw();
        });
    }

    dashdRefreshers.push(refresh);
    if (shown) refresh();
}
