// The Sessions table: server-side paging, search and sort, and the view
// grouped by project.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { emptyRow, setupSorting, updateSortIcons } from './datatable.js';
import { formatFullNumber, formatCompactNumber, displayNameFromPath, tokenCellHtml, formatRate } from './format.js';
import { currentFilterParams, filterLink } from './links.js';
import { projects } from './projects.js';
import { buildResumeCmd } from './resume.js';

let sessionsSort = { field: 'start', asc: false };

// Sessions are paged rather than all rendered: a few hundred sessions means a
// few hundred rows, each with resume commands and expandables, which is a
// multi-megabyte DOM for no benefit until someone scrolls to it.
const SESSIONS_PAGE_SIZE = 50;
let sessionsPage = 0;

// Columns in the table: the Go test holds the template and the cells to this.
const SESSIONS_COLUMNS = 10;

// Sessions are paged, sorted and searched on the server (/api/sessions), so the
// page never carries the whole session list and there is no hidden cap. The
// table header's data-sort names map onto the server's sort keys here.
const SESSION_SORT_KEYS = {
    project: 'project', start: 'first', duration: 'wall', llm_time: 'llm',
    tool_time: 'tool', avg_tps: 'tps', messages: 'calls', tokens: 'tokens',
    cost: 'cost', errors: 'errors',
};
let sessionsRows = [];
let sessionsTotal = 0;
let sessionsRequest = 0;

function sessionsQueryString() {
    const params = currentFilterParams();
    const search = document.getElementById('sessions-search');
    const q = (search && search.value || '').trim();
    if (q) params.set('q', q);
    params.set('sort', SESSION_SORT_KEYS[sessionsSort.field] || 'last');
    if (sessionsSort.asc) params.set('asc', '1');
    params.set('limit', String(SESSIONS_PAGE_SIZE));
    params.set('offset', String(sessionsPage * SESSIONS_PAGE_SIZE));
    return params.toString();
}

async function loadSessions() {
    const tbody = document.getElementById('sessions-tbody');
    if (!tbody || typeof fetch !== 'function') return;
    if (sessionsGrouped) {
        sessionsRequest++;
        renderSessionGroups();
        return;
    }
    const id = ++sessionsRequest;
    try {
        const resp = await fetch('/api/sessions?' + sessionsQueryString(), {
            headers: { Accept: 'application/json' },
        });
        if (!resp.ok) throw new Error('status ' + resp.status);
        const data = await resp.json();
        // A slower, older response must not overwrite a newer one.
        if (id !== sessionsRequest) return;
        sessionsRows = data.sessions || [];
        sessionsTotal = data.total || 0;
        if (!sessionsRows.length && sessionsTotal && sessionsPage) {
            // The page being looked at is gone, after a prune for instance.
            sessionsPage = Math.ceil(sessionsTotal / SESSIONS_PAGE_SIZE) - 1;
            loadSessions();
            return;
        }
    } catch (err) {
        if (id !== sessionsRequest) return;
        sessionsRows = [];
        sessionsTotal = 0;
        tbody.innerHTML = emptyRow(SESSIONS_COLUMNS, 'Could not load sessions. Try Refresh.');
        if (typeof window !== 'undefined' && typeof window.showDashdToast === 'function') {
            window.showDashdToast('Could not load sessions');
        }
        return;
    }
    renderSessions();
}

// Agents record no working directory for some sessions.
function projectLabel(path) {
    if (!path || path === 'unknown') return '(no project)';
    const name = displayNameFromPath(path);
    return name.length > 40 ? name.slice(0, 37) + '...' : name;
}

function sessionRowHtml(s) {
    const sessionUrl = '/session?uid=' + encodeURIComponent(s.uid);
    const resumePath = String(s.path || '').replace(/\\/g, '/');
    const resumeCmd = buildResumeCmd(s.agent_cmd, s.cwd, resumePath, s.resume_uid || s.uid);
    const project = projectLabel(s.cwd);
    const badge = (text, title) => text ? `<span class="badge" title="${title}">${escapeHtml(text)}</span>` : '';
    const models = s.models || [];
    return `
        <tr>
            <td class="project-name" title="${escapeHtml(s.cwd)}">
                <a class="session-name" href="${sessionUrl}">${escapeHtml(s.title || project)}</a>
                <div class="session-meta">${s.title ? escapeHtml(project) : ''}
                    ${badge(s.agent_cmd, 'Program')}${badge(models[0], escapeHtml(models.join(', ')))}${models.length > 1 ? badge('+' + (models.length - 1), escapeHtml(models.join(', '))) : ''}${badge(s.machine, 'Machine')}</div>
            </td>
            <td class="c-muted">${s.start_display}</td>
            <td class="c-muted numeric">${s.duration_display}</td>
            <td class="c-purple numeric">${s.llm_time_display}</td>
            <td class="c-yellow numeric">${s.tool_time_display || '0s'}</td>
            <td class="c-blue numeric">${formatRate(s.avg_tps)}</td>
            <td class="numeric" title="${formatFullNumber(s.messages)}">${formatCompactNumber(s.messages)}</td>
            <td class="tokens numeric">${tokenCellHtml(s)}</td>
            <td class="cost numeric">${formatMoney(s.cost)}</td>
            <td>
                <button data-copy-resume data-resume-cmd="${escapeHtml(resumeCmd)}" class="icon-btn" title="Copy resume command">Copy</button>
                ${s.orphaned
                ? '<span class="model-stat" title="This session\'s log is no longer on disk; its figures are kept">Log gone</span>'
                : ''}
                <a href="${sessionUrl}" class="session-link" title="View the stored calls">Open →</a>
            </td>
        </tr>
    `;
}

// Grouped view: one row per project, whose sessions load when it is opened. The
// project totals come from the page payload, so they cover every session and
// not just one page of them.
let sessionsGrouped = false;

function renderSessionGroups() {
    const tbody = document.getElementById('sessions-tbody');
    // Open groups stay open, showing their old rows until the new ones are here.
    const open = new Map();
    tbody.querySelectorAll('[data-group-project][aria-expanded="true"]').forEach(row => {
        open.set(row.dataset.groupProject, sessionGroupRows(row));
    });
    const query = (document.getElementById('sessions-search')?.value || '').trim().toLowerCase();
    const rows = projects.filter(p => !query || String(p.name).toLowerCase().includes(query))
        .sort((a, b) => b.last_activity - a.last_activity);
    const shownEl = document.getElementById('sessions-shown');
    if (shownEl) shownEl.textContent = rows.length + ' projects';
    ['sessions-prev', 'sessions-next'].forEach(id => {
        const btn = document.getElementById(id);
        if (btn) btn.disabled = true;
    });
    tbody.innerHTML = rows.length ? rows.map(p => `
        <tr class="expandable-row" data-group-project="${escapeHtml(p.name)}" tabindex="0" aria-expanded="false">
            <td class="project-name" title="${escapeHtml(p.name)}"><span class="expand-icon">▶</span> ${escapeHtml(projectLabel(p.name))} <span class="badge">${formatFullNumber(p.sessions)} sessions</span></td>
            <td class="c-muted">${p.last_activity_display}</td>
            <td></td>
            <td class="c-purple numeric">${p.llm_time_display}</td>
            <td class="c-yellow numeric">${p.tool_time_display}</td>
            <td class="c-blue numeric">${formatRate(p.avg_tps)}</td>
            <td class="numeric">${formatCompactNumber(p.messages)}</td>
            <td class="tokens numeric">${tokenCellHtml(p)}</td>
            <td class="cost numeric">${formatMoney(p.cost)}</td>
            <td></td>
        </tr>`).join('') : emptyRow(SESSIONS_COLUMNS, 'No projects in this view.');
    tbody.querySelectorAll('[data-group-project]').forEach(row => {
        const old = open.get(row.dataset.groupProject);
        if (!old) return;
        row.after(...old);
        toggleSessionGroup(row);
    });
}

// The session rows under an opened project.
function sessionGroupRows(row) {
    const rows = [];
    for (let r = row.nextElementSibling; r && !r.dataset.groupProject; r = r.nextElementSibling) rows.push(r);
    return rows;
}

export async function toggleSessionGroup(row) {
    const open = row.getAttribute('aria-expanded') === 'true';
    row.setAttribute('aria-expanded', open ? 'false' : 'true');
    row.classList.toggle('expanded', !open);
    if (open) {
        sessionGroupRows(row).forEach(r => r.remove());
        return;
    }
    const params = currentFilterParams();
    params.delete('project');
    params.append('project', row.dataset.groupProject);
    params.set('sort', 'last');
    params.set('limit', '200');
    try {
        const resp = await fetch('/api/sessions?' + params.toString(), { headers: { Accept: 'application/json' } });
        if (!resp.ok) throw new Error('status ' + resp.status);
        const data = await resp.json();
        if (row.getAttribute('aria-expanded') !== 'true') return;
        const more = data.total > data.sessions.length
            ? `<tr><td colspan="${SESSIONS_COLUMNS}" class="empty-row">Showing the newest ${data.sessions.length} of ${data.total}. <a href="${filterLink('project', row.dataset.groupProject)}">Show only this project</a></td></tr>` : '';
        sessionGroupRows(row).forEach(r => r.remove());
        row.insertAdjacentHTML('afterend', data.sessions.map(sessionRowHtml).join('') + more);
    } catch (_) {
        row.setAttribute('aria-expanded', 'false');
        if (typeof window.showDashdToast === 'function') window.showDashdToast('Could not load sessions');
    }
}

function renderSessions() {
    const tbody = document.getElementById('sessions-tbody');
    if (!tbody) return;

    const searchInput = document.getElementById('sessions-search');
    const shownEl = document.getElementById('sessions-shown');
    const countEl = document.getElementById('sessions-count');
    const prevBtn = document.getElementById('sessions-prev');
    const nextBtn = document.getElementById('sessions-next');
    const query = (searchInput?.value || '').trim();

    const totalPages = Math.max(1, Math.ceil(sessionsTotal / SESSIONS_PAGE_SIZE));
    if (countEl) countEl.textContent = sessionsTotal + ' sessions';
    if (shownEl) {
        const from = sessionsTotal ? sessionsPage * SESSIONS_PAGE_SIZE + 1 : 0;
        const to = Math.min(sessionsTotal, (sessionsPage + 1) * SESSIONS_PAGE_SIZE);
        shownEl.textContent = (query ? `${sessionsTotal} match “${query}” · ` : '') +
            `${from}–${to} of ${sessionsTotal} · page ${sessionsPage + 1} of ${totalPages}`;
    }
    if (prevBtn) prevBtn.disabled = sessionsPage === 0;
    if (nextBtn) nextBtn.disabled = sessionsPage >= totalPages - 1;

    if (!sessionsRows.length) {
        tbody.innerHTML = emptyRow(SESSIONS_COLUMNS, query
            ? 'No sessions match this filter.'
            : 'No sessions in this view.');
        return;
    }

    tbody.innerHTML = sessionsRows.map(sessionRowHtml).join('');
}

function setupSessionsToolbar() {
    const search = document.getElementById('sessions-search');
    const prev = document.getElementById('sessions-prev');
    const next = document.getElementById('sessions-next');
    if (!search && !prev && !next) return; // Section not rendered

    // Debounced because every change is a request.
    if (search) {
        let timer = null;
        search.addEventListener('input', () => {
            clearTimeout(timer);
            timer = setTimeout(() => {
                sessionsPage = 0;
                loadSessions();
            }, 200);
        });
    }
    const group = document.getElementById('sessions-group');
    group?.addEventListener('click', () => {
        sessionsGrouped = !sessionsGrouped;
        group.setAttribute('aria-pressed', sessionsGrouped ? 'true' : 'false');
        group.textContent = sessionsGrouped ? 'Ungroup' : 'Group by project';
        loadSessions();
    });
    prev?.addEventListener('click', () => {
        if (sessionsPage > 0) {
            sessionsPage -= 1;
            loadSessions();
        }
    });
    next?.addEventListener('click', () => {
        sessionsPage += 1;
        loadSessions();
    });
}

// The page can ask for a session ordering, as insight links do (?sort=errors).
function sortFromQuery() {
    const q = new URLSearchParams((typeof location !== 'undefined' && location.search) || '');
    const want = q.get('sort');
    if (!want) return;
    const field = Object.keys(SESSION_SORT_KEYS).find(k => SESSION_SORT_KEYS[k] === want || k === want);
    if (field) {
        sessionsSort.field = field;
        sessionsSort.asc = q.get('asc') === '1';
    }
}

// Set up after the projects: the grouped view draws from them, so on a refresh
// they must be refilled first.
export function setupSessions() {
    setupSessionsToolbar();
    setupSorting('sessions-table', sessionsSort, () => { sessionsPage = 0; loadSessions(); });
    sortFromQuery();
    dashdRefreshers.push(quiet => {
        if (!quiet) sessionsPage = 0;
        loadSessions();
    });
    loadSessions();
    updateSortIcons('sessions-table', sessionsSort);
}
