// The Projects table and its expandable model and tool breakdown.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { dashboardData, refillArray } from './data.js';
import { emptyRow, sortData, setupSorting, updateSortIcons } from './datatable.js';
import { formatFullNumber, formatCompactNumber, displayNameFromPath, tokenTitle, tokenDetailText, tokenCellHtml, formatRate } from './format.js';

export const projects = (dashboardData.projects || []).slice();
let projectSort = { field: 'last_activity', asc: false };

// Columns in the table: the Go test holds the template and the cells to this.
const PROJECTS_COLUMNS = 10;

function renderProjects() {
    const tbody = document.getElementById('projects-tbody');
    if (!tbody) return;
    const sorted = sortData(projects, projectSort);
    if (!sorted.length) {
        tbody.innerHTML = emptyRow(PROJECTS_COLUMNS, 'No projects in this view.');
        return;
    }
    tbody.innerHTML = sorted.map((p, idx) => {
        const displayName = displayNameFromPath(p.name);
        const shortName = displayName.length > 50 ? displayName.slice(0, 47) + '...' : displayName;
        const rowId = 'project-' + idx;

        // Build model breakdown HTML
        const modelRows = p.models.map(m => `
            <div class="model-item">
                <span class="model-name">${escapeHtml(m.name)}</span>
                <span class="model-stat" title="${formatFullNumber(m.messages)} msgs">${formatCompactNumber(m.messages)} msgs</span>
                <span class="model-stat token-wide" title="${escapeHtml(tokenTitle(m))}">${formatCompactNumber(m.tokens)} tok</span>
                <span class="model-stat token-detail-wide">${escapeHtml(tokenDetailText(m, true))}</span>
                <span class="model-stat c-blue">${formatRate(m.avg_tps)} tok/s</span>
                <span class="model-stat cost">${formatMoney(m.cost)}</span>
            </div>
        `).join('');

        // Build tool breakdown HTML
        const toolRows = (p.tools || []).map(t => `
            <div class="model-item">
                <span class="model-name c-yellow">${escapeHtml(t.name)}</span>
                <span class="model-stat" title="${formatFullNumber(t.calls)} calls">${formatCompactNumber(t.calls)} calls</span>
                <span class="model-stat c-yellow">${t.time_display}</span>
                <span class="model-stat">avg ${t.avg_time_display}</span>
                ${t.errors > 0 ? `<span class="model-stat c-red">${t.errors} errors</span>` : ''}
            </div>
        `).join('');

        return `
            <tr class="expandable-row" data-toggle-project="${rowId}" tabindex="0" aria-expanded="false">
                <td class="project-name" title="${escapeHtml(p.name)}"><span class="expand-icon">▶</span> ${escapeHtml(shortName)}</td>
                <td class="numeric">${formatFullNumber(p.sessions)}</td>
                <td class="numeric" title="${formatFullNumber(p.messages)}">${formatCompactNumber(p.messages)}</td>
                <td class="tokens numeric">${tokenCellHtml(p)}</td>
                <td class="c-purple numeric">${p.llm_time_display}</td>
                <td class="c-yellow numeric">${p.tool_time_display}</td>
                <td class="c-blue numeric">${formatRate(p.avg_tps)}</td>
                <td class="cost numeric">${formatMoney(p.cost)}</td>
                <td class="numeric" title="average cost per session">${formatMoney(Number(p.per_session || 0))}</td>
                <td class="c-muted">${p.last_activity_display}</td>
            </tr>
            <tr class="model-breakdown" id="${rowId}">
                <td colspan="${PROJECTS_COLUMNS}">
                    <div class="model-tree">
                        <div class="detail-line"><strong>Path:</strong> ${escapeHtml(p.name)}
                            · <a href="/?project=${encodeURIComponent(p.name)}&view=sessions">Sessions in this project &rarr;</a></div>
                        <div class="detail-line" title="${escapeHtml(tokenTitle(p))}"><strong>Tokens:</strong> ${formatCompactNumber(p.tokens)} ${tokenDetailText(p, true) ? `(${escapeHtml(tokenDetailText(p, true))})` : ''}</div>
                        <div class="detail-heading">Models:</div>
                        ${modelRows || '<div class="c-muted">No model data</div>'}
                        ${toolRows ? `<div class="detail-heading detail-heading-spaced">Tools:</div>${toolRows}` : ''}
                    </div>
                </td>
            </tr>
        `;
    }).join('');
}

export function toggleProjectRow(rowId, trigger) {
    const row = document.getElementById(rowId);
    const parentRow = trigger || document.querySelector('[data-toggle-project="' + rowId + '"]');
    row.classList.toggle('show');
    parentRow.classList.toggle('expanded');
    // The disclosure is announced by aria-expanded, so a keyboard user hears
    // the state change rather than only seeing the row open.
    const nowExpanded = parentRow.classList.contains('expanded');
    parentRow.setAttribute('aria-expanded', nowExpanded ? 'true' : 'false');
}

export function setupProjects() {
    setupSorting('projects-table', projectSort, renderProjects);
    dashdRefreshers.push(() => {
        const open = new Set(Array.from(document.querySelectorAll('#projects-tbody tr.expanded .project-name')).map(td => td.title));
        refillArray(projects, dashboardData.projects);
        renderProjects();
        document.querySelectorAll('#projects-tbody [data-toggle-project]').forEach(row => {
            if (open.has(row.cells[0].title)) toggleProjectRow(row.dataset.toggleProject, row);
        });
    });
    renderProjects();
    updateSortIcons('projects-table', projectSort);
}
