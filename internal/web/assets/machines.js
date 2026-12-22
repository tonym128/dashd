// The Machines table.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { dashboardData, refillArray } from './data.js';
import { emptyRow, sortData, setupSorting } from './datatable.js';
import { formatFullNumber, formatCompactNumber, tokenTitle } from './format.js';
import { filterLink } from './links.js';

const machines = (dashboardData.machines || []).slice();
const machineSort = { field: 'cost', asc: false };

function renderMachines() {
    const tbody = document.getElementById('machines-tbody');
    if (!tbody) return;
    const sorted = sortData(machines, machineSort);
    if (!sorted.length) {
        tbody.innerHTML = emptyRow(10, 'No machine calls in this view.');
        return;
    }
    tbody.innerHTML = sorted.map(m => `
        <tr>
            <td><a class="badge" href="${filterLink('machine', m.name)}" title="Filter to this machine">${escapeHtml(m.name)}</a></td>
            <td class="numeric" title="${formatFullNumber(m.sessions)}">${formatCompactNumber(m.sessions)}</td>
            <td class="numeric" title="${formatFullNumber(m.messages)}">${formatCompactNumber(m.messages)}</td>
            <td class="numeric tokens" title="${escapeHtml(tokenTitle(m))}">${formatCompactNumber(m.tokens)}</td>
            <td class="numeric tokens" title="${formatFullNumber(m.input_tokens)}">${formatCompactNumber(m.input_tokens)}</td>
            <td class="numeric tokens" title="${formatFullNumber(m.output_tokens)}">${formatCompactNumber(m.output_tokens)}</td>
            <td class="numeric tokens" title="${formatFullNumber(m.cache_read_tokens)}">${formatCompactNumber(m.cache_read_tokens)}</td>
            <td class="numeric cost">${formatMoney(Number(m.cost || 0))}</td>
            <td class="numeric">${formatMoney(Number(m.per_session || 0))}</td>
            <td class="numeric">
                <div class="bar-container bar-inline">
                    <div class="bar" data-w="${Number(m.pct || 0)}%"></div>
                </div>
                ${Number(m.pct || 0).toFixed(1)}%
            </td>
        </tr>
    `).join('');
}

export function setupMachines() {
    if (document.getElementById('machines-tbody')) {
        setupSorting('machines-table', machineSort, renderMachines);
        renderMachines();
        dashdRefreshers.push(() => {
            refillArray(machines, dashboardData.machines);
            renderMachines();
        });
    }
}
