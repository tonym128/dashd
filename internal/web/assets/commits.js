// Cost by commit, branch and pull request, on the Planning view.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { emptyRow } from './datatable.js';
import { formatCompactNumber, displayNameFromPath } from './format.js';
import { currentFilterParams } from './links.js';

const SPEND_NAMES = { commit: 'Commit', branch: 'Branch', pr: 'Pull request' };
const SPEND_SORTS = ['cost', 'recent', 'tokens', 'calls'];
const spendState = { by: 'commit', sort: 'cost' };

// Fetched rather than embedded: what may be named depends on who is looking.
export async function loadCommits() {
    const body = document.getElementById('commits-tbody');
    if (!body) return;
    const params = currentFilterParams();
    params.set('by', spendState.by);
    params.set('sort', spendState.sort);
    const wanted = params.toString();
    spendState.wanted = wanted;
    let doc;
    try {
        const resp = await fetch('/api/commits?' + wanted, { headers: { 'Accept': 'application/json' } });
        if (!resp.ok) throw new Error((await resp.text()).trim() || ('status ' + resp.status));
        doc = await resp.json();
    } catch (err) {
        if (spendState.wanted !== wanted) return;
        body.innerHTML = emptyRow(7, 'Could not load spend by commit: ' + escapeHtml(String(err)));
        const foot = document.getElementById('commits-tfoot');
        if (foot) foot.innerHTML = '';
        return;
    }
    // A slower answer to an earlier choice must not replace a later one.
    if (spendState.wanted === wanted) renderCommits(doc);
}

// The server links only to hosts it knows; anything but https is dropped here too.
function spendLink(url, html) {
    if (!/^https:\/\//.test(url || '')) return html;
    return `<a href="${escapeHtml(url)}" target="_blank" rel="noopener noreferrer">${html}</a>`;
}

function spendBranch(name) {
    return String(name).startsWith('h:') ? `${name} (name not sent)` : name;
}

function spendName(by, e) {
    const pr = e.pr ? spendLink(e.pr_url, '#' + (Number(e.pr) || 0)) : '';
    if (by === 'branch') return escapeHtml(spendBranch(e.branch));
    const subject = escapeHtml(e.subject || '(subject not sent)');
    if (by === 'pr') return `${pr} ${e.subject ? subject : escapeHtml(e.branch ? spendBranch(e.branch) : '')}`;
    // A squash merge's subject already names its pull request.
    const named = e.pr && String(e.subject || '').includes('#' + e.pr);
    return `${spendLink(e.url, `<code>${escapeHtml(String(e.hash).slice(0, 8))}</code>`)} ${subject}${pr && !named ? ' ' + pr : ''}`;
}

function spendWhen(ts) {
    const d = new Date((Number(ts) || 0) * 1000);
    const two = n => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}`;
}

function renderCommits(doc) {
    const body = document.getElementById('commits-tbody');
    if (!body || !doc) return;
    const by = doc.by || 'commit';
    const head = document.getElementById('commits-name-head');
    if (head) head.textContent = SPEND_NAMES[by] || 'Name';
    const pct = v => `${(Number(v) || 0).toFixed(1)}%`;
    const entries = doc.entries || [];
    body.innerHTML = entries.length ? entries.map(e => `
        <tr>
            <td class="project-name" title="${escapeHtml(by === 'commit' && e.branch ? 'On ' + spendBranch(e.branch) : '')}" data-sort-value="${escapeHtml(by === 'pr' ? e.pr : by === 'branch' ? e.branch : e.subject)}">${spendName(by, e)}</td>
            <td>${spendWhen(e.ts)}</td>
            <td title="${escapeHtml(e.repo)}">${escapeHtml(displayNameFromPath(e.repo))}</td>
            <td class="numeric">${formatCompactNumber(e.calls)}</td>
            <td class="numeric"><span class="cost">${formatMoney(e.cost_usd)}</span></td>
            <td class="numeric">${pct(e.pct)}</td>
            <td class="numeric">${Math.round(Number(e.by_branch_pct) || 0)}%</td>
        </tr>`).join('') : emptyRow(7, 'Nothing in this view could be matched. Commits and branches are read only by dashd push or serve-and-scan with -git; it is off by default because it records commit subjects and branch names.');

    // The rest, so the rows and these add up to the view's total.
    const row = (label, note, g) => g && g.calls > 0 ? `
        <tr class="muted">
            <td colspan="3" title="${escapeHtml(note)}">${escapeHtml(label)}</td>
            <td class="numeric">${formatCompactNumber(g.calls)}</td>
            <td class="numeric">${formatMoney(g.cost_usd)}</td>
            <td class="numeric">${pct(g.pct)}</td><td></td>
        </tr>` : '';
    const more = doc.more;
    const why = {
        commit: 'Work that was not committed, not committed yet, or done where dashd knows no commits',
        branch: 'No branch recorded, and no commit to tell it from',
        pr: 'Work on no known pull request',
    }[by];
    const foot = document.getElementById('commits-tfoot');
    if (foot) {
        foot.innerHTML = [
            row(`${more ? more.entries : 0} more`, 'Entries past the ones listed', more),
            row('Unattributed', why, doc.unattributed),
            row('Private developers', 'Work of developers who have not chosen to share: counted, not named', doc.private),
            row('Total', 'All spend in this view', doc.total),
        ].join('');
    }
    const note = document.getElementById('commits-note');
    if (note) {
        // Said above the table too, whose last rows are out of sight.
        const parts = [];
        const loose = doc.unattributed;
        if (loose && loose.calls > 0) parts.push(`${formatMoney(loose.cost_usd)} of ${formatMoney(doc.total.cost_usd)} (${pct(loose.pct)}) is unattributed.`);
        const unused = Number(doc.commits_without_usage) || 0;
        if (unused) parts.push(`${unused} of ${doc.commits_known} commits made in this view had no recorded usage and are not listed.`);
        note.textContent = parts.join(' ');
    }
}

export function setupCommits() {
    dashdRefreshers.push(() => {
        const section = document.getElementById('commits-section');
        if (section && section.classList && !section.classList.contains('is-hidden')) loadCommits();
    });
    const by = document.getElementById('commits-by');
    const sort = document.getElementById('commits-sort');
    if (!by || !sort || !by.addEventListener) return;
    try {
        const saved = JSON.parse(localStorage.getItem('dashd:commits') || '{}');
        if (SPEND_NAMES[saved.by]) spendState.by = saved.by;
        if (SPEND_SORTS.includes(saved.sort)) spendState.sort = saved.sort;
    } catch (_) {}
    by.value = spendState.by;
    sort.value = spendState.sort;
    const changed = () => {
        spendState.by = by.value;
        spendState.sort = sort.value;
        try { localStorage.setItem('dashd:commits', JSON.stringify({ by: by.value, sort: sort.value })); } catch (_) {}
        loadCommits();
    };
    by.addEventListener('change', changed);
    sort.addEventListener('change', changed);
}
