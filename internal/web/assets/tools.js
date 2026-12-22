// The Tools table.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { dashboardData, refillArray } from './data.js';
import { emptyRow, sortData, setupSorting, updateSortIcons } from './datatable.js';
import { formatFullNumber, formatCompactNumber } from './format.js';

// Columns in the table: the Go test holds the template and the cells to this.
const TOOLS_COLUMNS = 8;

const tools = (dashboardData.tools || []).slice();
let toolSort = { field: 'time', asc: false };

function renderTools() {
    const tbody = document.getElementById('tools-tbody');
    if (!tbody) return;
    const sorted = sortData(tools, toolSort);
    if (!sorted.length) {
        tbody.innerHTML = emptyRow(TOOLS_COLUMNS, 'No tool calls in this view.');
        return;
    }

    // The cost attributed to each tool is what the column header promises, so it
    // is what is rendered; the bar underneath is that tool's share of the total
    // attributed cost, not a share of wall time.
    const totalCostAttributed = tools.reduce((sum, t) => sum + (Number(t.cost) || 0), 0);

    tbody.innerHTML = sorted.map(t => {
        const errorClass = t.errors > 0 ? 'c-red' : 'c-muted';
        const share = totalCostAttributed > 0
            ? (Number(t.cost) || 0) / totalCostAttributed * 100
            : 0;
        return `
            <tr>
                <td><span class="model-tag model-other">${escapeHtml(t.name)}</span></td>
                <td class="numeric" title="${formatFullNumber(t.calls)}">${formatCompactNumber(t.calls)}</td>
                <td class="c-yellow numeric">${t.time_display}</td>
                <td class="c-muted numeric">${t.avg_time_display}</td>
                <td class="${errorClass} numeric">${t.errors}</td>
                <td class="numeric" title="share of attributed cost: ${share.toFixed(1)}%">
                    <span class="cost">${formatMoney((Number(t.cost) || 0))}</span>
                    <div class="bar-container bar-inline">
                        <div class="bar" data-w="${share.toFixed(1)}%" data-bg="var(--accent-green)"></div>
                    </div>
                </td>
                <td class="numeric">${formatMoney(Number(t.avg_followup) || 0, 4)}</td>
                <td class="numeric">${formatMoney(Number(t.max_followup) || 0, 4)}</td>
            </tr>
        `;
    }).join('');
}

export function setupTools() {
    setupSorting('tools-table', toolSort, renderTools);
    dashdRefreshers.push(() => {
        refillArray(tools, dashboardData.tools);
        renderTools();
    });
    renderTools();
    updateSortIcons('tools-table', toolSort);
}
