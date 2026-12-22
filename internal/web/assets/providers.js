// The Providers table.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { dashboardData, refillArray } from './data.js';
import { emptyRow, sortData, setupSorting, updateSortIcons } from './datatable.js';
import { formatFullNumber, formatCompactNumber, tokenTitle, formatRate } from './format.js';
import { filterLink } from './links.js';

// Columns in the table: the Go test holds the template and the cells to this.
const PROVIDERS_COLUMNS = 11;

const providers = (dashboardData.providers || []).slice();
let providerSort = { field: 'cost', asc: false };

function renderProviders() {
    const tbody = document.getElementById('providers-tbody');
    if (!tbody) return;
    const sorted = sortData(providers, providerSort);
    if (!sorted.length) {
        tbody.innerHTML = emptyRow(PROVIDERS_COLUMNS, 'No provider calls in this view.');
        return;
    }

    tbody.innerHTML = sorted.map(p => {
        const provClass = 'provider-' + p.name.toLowerCase().replace(/[^a-z0-9]/g, '');
        const breakdown = tokenTitle(p);
        const modelsList = (p.models && p.models.length > 0)
            ? 'Models: ' + p.models.join(', ')
            : p.name;

        return `
            <tr>
                <td><a href="${filterLink('model', p.models || [])}" class="model-tag ${escapeHtml(provClass)}" title="${escapeHtml(modelsList)}">${escapeHtml(p.name)}</a></td>
                <td class="numeric" title="${formatFullNumber(p.messages)}">${formatCompactNumber(p.messages)}</td>
                <td class="tokens numeric" title="${escapeHtml(breakdown)}">${formatCompactNumber(p.tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(p.input_tokens)}">${formatCompactNumber(p.input_tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(p.output_tokens)}">${formatCompactNumber(p.output_tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(p.cache_read_tokens)}">${formatCompactNumber(p.cache_read_tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(p.cache_write_tokens)}">${formatCompactNumber(p.cache_write_tokens)}</td>
                <td class="tokens numeric" title="${formatFullNumber(p.reasoning_tokens)}">${formatCompactNumber(p.reasoning_tokens)}</td>
                <td class="c-blue numeric">${formatRate(p.avg_tps)}</td>
                <td class="cost numeric">${formatMoney(p.cost)}</td>
                <td class="numeric">
                    <div class="bar-container bar-inline">
                        <div class="bar" data-w="${p.pct}%"></div>
                    </div>
                    ${p.pct.toFixed(1)}%
                </td>
            </tr>
        `;
    }).join('');
}

export function setupProviders() {
    setupSorting('providers-table', providerSort, renderProviders);
    dashdRefreshers.push(() => {
        refillArray(providers, dashboardData.providers);
        renderProviders();
    });
    renderProviders();
    updateSortIcons('providers-table', providerSort);
}
