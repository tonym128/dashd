// The Subagents table: the main agent against each subagent type.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { dashboardData, refillArray } from './data.js';
import { emptyRow, sortData, setupSorting } from './datatable.js';
import { formatFullNumber, formatCompactNumber } from './format.js';

// Columns in the table: the Go test holds the template and the cells to this.
const SUBAGENTS_COLUMNS = 8;

const subagents = (dashboardData.subagents || []).slice();
let subagentSort = { field: 'cost', asc: false };

function renderSubagents() {
    const tbody = document.getElementById('subagents-tbody');
    if (!tbody) return;
    const sorted = sortData(subagents, subagentSort);
    if (!sorted.length) {
        tbody.innerHTML = emptyRow(SUBAGENTS_COLUMNS, 'No calls in this view.');
        return;
    }
    tbody.innerHTML = sorted.map(a => `
            <tr>
                <td><span class="model-tag ${a.main ? 'model-claude' : 'model-other'}">${escapeHtml(a.name)}</span></td>
                <td class="numeric">${formatCompactNumber(a.sessions)}</td>
                <td class="numeric" title="${formatFullNumber(a.calls)}">${formatCompactNumber(a.calls)}</td>
                <td class="numeric" title="${formatFullNumber(a.tokens)}">${formatCompactNumber(a.tokens)}</td>
                <td class="numeric">${formatCompactNumber(Math.round(Number(a.avg_context) || 0))}</td>
                <td class="numeric">${formatCompactNumber(a.tool_uses)}</td>
                <td class="numeric">${formatMoney(Number(a.per_call) || 0, 4)}</td>
                <td class="numeric" title="${(Number(a.pct) || 0).toFixed(1)}% of spend"><span class="cost">${formatMoney(Number(a.cost) || 0)}</span></td>
            </tr>
        `).join('');
}

export function setupSubagents() {
    setupSorting('subagents-table', subagentSort, renderSubagents);
    dashdRefreshers.push(() => {
        refillArray(subagents, dashboardData.subagents);
        renderSubagents();
    });
    renderSubagents();
}
