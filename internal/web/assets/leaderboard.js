// The Leaderboard view: the top entries by one dimension and metric.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { emptyRow } from './datatable.js';
import { formatCompactNumber, formatFullNumber, formatRate } from './format.js';
import { currentFilterParams } from './links.js';

const LEADER_NAMES = { model: 'Model', agent: 'Agent', project: 'Project', repo: 'Repository', machine: 'Machine', developer: 'Developer' };
const LEADER_METRICS = { cost: 'Cost', tokens: 'Tokens', output: 'Output tokens', calls: 'Calls', tps: 'Tokens / s' };
const leaderState = { by: 'model', metric: 'cost' };

function leaderValue(metric, v) {
    const n = Number(v) || 0;
    if (metric === 'cost') return formatMoney(n);
    if (metric === 'tps') return n < 10 ? formatRate(n) : formatFullNumber(n);
    return formatCompactNumber(n);
}

function leaderMove(e) {
    if (!e.prev_rank) return '<span class="leader-move leader-new" title="Not ranked in the previous period">new</span>';
    const d = e.prev_rank - e.rank;
    if (d > 0) return `<span class="leader-move leader-up" title="Up from #${e.prev_rank}">▲ ${d}</span>`;
    if (d < 0) return `<span class="leader-move leader-down" title="Down from #${e.prev_rank}">▼ ${-d}</span>`;
    return '<span class="leader-move" title="Same place as the previous period">–</span>';
}

export async function loadLeaderboard() {
    const body = document.getElementById('leaderboard-tbody');
    if (!body) return;
    const params = currentFilterParams();
    params.set('by', leaderState.by);
    params.set('metric', leaderState.metric);
    params.set('limit', '25');
    let doc;
    try {
        const resp = await fetch('/api/leaderboard?' + params.toString(), { headers: { 'Accept': 'application/json' } });
        if (!resp.ok) throw new Error((await resp.text()).trim() || ('status ' + resp.status));
        doc = await resp.json();
    } catch (err) {
        body.innerHTML = emptyRow(8, 'Could not load the leaderboard: ' + escapeHtml(String(err)));
        return;
    }
    renderLeaderboard(doc);
}

function renderLeaderboard(doc) {
    const body = document.getElementById('leaderboard-tbody');
    if (!body || !doc) return;
    const metric = doc.metric || 'cost';
    const hasPrev = !!doc.prev_from;
    const nameHead = document.getElementById('leaderboard-name-head');
    if (nameHead) nameHead.textContent = LEADER_NAMES[doc.by] || 'Name';
    // The bar column shows the ranked figure, so its own column is hidden.
    const table = document.getElementById('leaderboard-table');
    if (table && table.setAttribute) table.setAttribute('data-metric', metric);
    const valueHead = document.getElementById('leaderboard-value-head');
    if (valueHead) valueHead.textContent = LEADER_METRICS[metric] || metric;
    const period = document.getElementById('leaderboard-period');
    if (period) period.textContent = doc.from ? `${doc.from} – ${doc.to}${hasPrev ? ` vs ${doc.prev_from} – ${doc.prev_to}` : ''}` : 'all time';
    const entries = doc.entries || [];
    const top = entries.length ? Math.max(...entries.map(e => Number(e.value) || 0)) : 0;
    const filterKey = { model: 'model', agent: 'agent', project: 'project', machine: 'machine', developer: 'developer' }[doc.by];
    const label = e => {
        const text = e.key === '' ? '(none)' : e.key;
        const name = filterKey && e.key !== '' ? `<a href="/?${filterKey}=${encodeURIComponent(e.key)}">${escapeHtml(text)}</a>` : escapeHtml(text);
        return name + (e.you ? ' <span class="badge">you</span>' : '');
    };
    const rows = entries.map(e => {
        const width = top > 0 ? Math.max(2, (Number(e.value) || 0) / top * 100) : 0;
        const medal = e.rank <= 3 ? ` leader-rank-${e.rank}` : '';
        return `
        <tr>
            <td class="numeric"><span class="leader-rank${medal}">${e.rank}</span></td>
            <td>${hasPrev ? leaderMove(e) : ''}</td>
            <td title="${escapeHtml(e.key)}">${label(e)}</td>
            <td><div class="leader-bar-cell"><div class="leader-bar"><span data-w="${width.toFixed(1)}%"></span></div><span class="leader-value">${leaderValue(metric, e.value)}</span></div></td>
            <td class="numeric lb-col-cost"><span class="cost">${formatMoney(Number(e.cost_usd) || 0)}</span></td>
            <td class="numeric lb-col-tokens">${formatCompactNumber(e.total_tokens)}</td>
            <td class="numeric lb-col-calls">${formatCompactNumber(e.calls)}</td>
            <td class="numeric">${metric === 'tps' ? '–' : `${(Number(e.pct) || 0).toFixed(1)}%`}</td>
        </tr>`;
    });
    const group = (text, g, note) => g && g.calls > 0 ? `
        <tr class="muted">
            <td></td><td></td><td title="${escapeHtml(note)}">${escapeHtml(text)}</td><td></td>
            <td class="numeric lb-col-cost"><span class="cost">${formatMoney(Number(g.cost_usd) || 0)}</span></td>
            <td class="numeric lb-col-tokens">${formatCompactNumber(g.total_tokens)}</td>
            <td class="numeric lb-col-calls">${formatCompactNumber(g.calls)}</td><td></td>
        </tr>` : '';
    if (doc.more) rows.push(`<tr class="muted"><td></td><td></td><td colspan="6">and ${doc.more} more</td></tr>`);
    const priv = doc.private;
    if (priv) rows.push(group(`Private (${priv.developers || 0} developer${priv.developers === 1 ? '' : 's'}, not ranked)`, priv,
        'Developers who have not chosen to share: counted, not named'));
    rows.push(group('Unattributed (not ranked)', doc.unattributed, 'Usage pushed without a developer'));
    const html = rows.join('');
    body.innerHTML = html.trim() ? html : emptyRow(8, metric === 'tps' ? 'No entry has 30 s of timed calls in this view.' : 'No usage in this view.');
}

function setupLeaderboardControls() {
    const by = document.getElementById('leaderboard-by');
    if (!by || !by.addEventListener) return;
    try {
        const saved = JSON.parse(localStorage.getItem('dashd:leaderboard') || '{}');
        if (saved.by && [...by.options].some(o => o.value === saved.by)) leaderState.by = saved.by;
        if (saved.metric && LEADER_METRICS[saved.metric]) leaderState.metric = saved.metric;
    } catch (_) {}
    by.value = leaderState.by;
    const buttons = document.querySelectorAll('[data-leader-metric]');
    const sync = () => buttons.forEach(b => b.setAttribute('aria-pressed', String(b.dataset.leaderMetric === leaderState.metric)));
    const save = () => { try { localStorage.setItem('dashd:leaderboard', JSON.stringify(leaderState)); } catch (_) {} };
    sync();
    by.addEventListener('change', () => { leaderState.by = by.value; save(); loadLeaderboard(); });
    buttons.forEach(b => b.addEventListener('click', () => {
        leaderState.metric = b.dataset.leaderMetric;
        sync(); save(); loadLeaderboard();
    }));
}

export function setupLeaderboard() {
    setupLeaderboardControls();
    dashdRefreshers.push(() => {
        const leaderSection = document.getElementById('leaderboard-section');
        if (leaderSection && leaderSection.classList && !leaderSection.classList.contains('is-hidden')) loadLeaderboard();
    });
}
