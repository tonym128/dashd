// The Admin view's budgets: the overall soft ones, kept in the database, and
// the proxy's, kept in its budgets file.
//
// Each form remembers what it was filled from and sends it back, so the server
// can refuse a change that would undo someone else's.

import { escapeHtml, formatMoney } from './util.js';

const budgetsUrl = '/api/admin/budgets';
// The last reply from the server, and the budget being edited: null, or
// { original, revision }.
let budgetsDoc = null;
let budgetEdit = null;

const budgetScopes = {
    agent: { label: 'Program', hint: '', names: 'agent' },
    model: { label: 'Model', hint: 'End with * to match every model starting that way.', names: 'model' },
    machine: { label: 'Machine', hint: '', names: 'machine' },
    project: { label: 'Project path', hint: 'Covers every project whose path starts with this.', names: 'project' },
    tag: { label: 'Tag', hint: 'From the -tags-file the proxy was started with.', names: 'tag' },
    developer: { label: 'Developer', hint: 'The proxy names one with -developer.', names: '' },
};

// Fetched rather than embedded: only an admin has the view, and only the open
// view needs it.
export async function loadBudgets() {
    if (!document.getElementById('proxy-budgets-section')) return;
    try {
        const resp = await fetch(budgetsUrl, { headers: { 'Accept': 'application/json' } });
        if (!resp.ok) throw new Error('status ' + resp.status);
        budgetsDoc = await resp.json();
    } catch (err) {
        showBudgetError('soft-budgets-error', 'Could not load the budgets: ' + err.message);
        return;
    }
    showBudgetError('soft-budgets-error', '');
    (budgetsDoc.soft || []).forEach(renderSoftBudget);
    renderProxyBudgets(budgetsDoc.proxy || {});
}

function showBudgetError(id, msg) {
    const el = document.getElementById(id);
    if (!el) return;
    el.textContent = msg;
    el.hidden = !msg;
}

// usageBar draws spend against a limit. The state is also in words, so it
// does not depend on the colour.
function usageBar(name, spent, limit, warnAt, actAt) {
    const pct = limit > 0 ? spent / limit * 100 : 0;
    const state = pct >= actAt ? 'over' : warnAt > 0 && pct >= warnAt ? 'forecast' : 'ok';
    const word = state === 'over' ? ' <span class="c-red">over</span>' : state === 'forecast' ? ' <span class="c-yellow">near</span>' : '';
    return `<progress class="budget-${state}" max="100" value="${Math.min(100, pct).toFixed(0)}" aria-label="${escapeHtml(name)} used"></progress> ${pct.toFixed(0)}%${word}`;
}

function renderSoftBudget(b) {
    const el = part => document.getElementById(`soft-${b.period}-${part}`);
    const input = el('limit');
    if (!input) return;
    const when = b.period === 'day' ? 'today' : 'this month';
    const spent = `${formatMoney(b.spent_usd)} spent ${when}` + (b.projected_usd ? `, ${formatMoney(b.projected_usd)} projected` : '');
    el('use').innerHTML = b.limit_usd > 0
        ? `<p>${usageBar(b.period === 'day' ? 'Daily budget' : 'Monthly budget', b.spent_usd, b.limit_usd, 0, 100)}</p><p>${spent}, of ${formatMoney(b.limit_usd)}.</p>`
        : `<p>No budget. ${spent}.</p>`;
    // Someone part way through typing keeps what they typed.
    if (document.activeElement !== input) input.value = b.limit_usd > 0 ? b.limit_usd : '';
    input.disabled = !!b.flag;
    const flag = el('flag');
    flag.hidden = !b.flag;
    flag.textContent = b.flag ? `Set by ${b.flag} on the server's command line, which overrides this page. `
        + (b.stored_usd > 0 ? `Without the flag, the ${formatMoney(b.stored_usd)} saved here applies.` : 'Remove the flag to set it here.') : '';
    el('remove').hidden = !!b.flag || !(b.stored_usd > 0);
    el('save').hidden = !!b.flag;
}

function renderProxyBudgets(p) {
    const note = document.getElementById('proxy-budgets-note');
    const path = `<code>${escapeHtml(p.path)}</code>`;
    if (!p.configured) {
        note.innerHTML = 'Budgets that <code>dashd proxy</code> enforces are in the file given to it with <code>-budgets-file</code>. '
            + 'This server was not started with one, so there is nothing to edit here. If the proxy runs on this machine, start the server with the same '
            + '<code>-budgets-file</code>. A proxy on another machine reads its own file; edit it there.';
    } else {
        note.innerHTML = `Saved to ${path} on the server${p.exists ? '' : ', which the first budget creates'}. A proxy started with <code>-budgets-file</code> on that same file `
            + 'takes a change within about 10 seconds; one older than this server needs a restart. A proxy on another machine has its own file and does not see these. '
            + 'Only requests through the proxy can be throttled or blocked. Spend is what this server has recorded; a proxy run with <code>-remote</code> counts only its own calls, and overrides given to a proxy are not shown.';
    }
    const unknown = p.unknown || [];
    showBudgetError('proxy-budgets-error', p.error ? `This file cannot be edited here until it is fixed by hand, and a proxy will not start with it: ${p.error}`
        : unknown.length ? `This version does not know ${unknown.join(', ')}. It is kept, but a proxy of this version refuses the file.` : '');
    document.getElementById('proxy-budgets-editor').hidden = !p.configured || !!p.error;
    const rows = p.budgets || [];
    document.getElementById('proxy-budgets-tbody').innerHTML = rows.length ? rows.map(r => {
        const b = r.budget;
        const name = escapeHtml(b.name);
        return `<tr>
            <td>${name}</td>
            <td>${b.scope === 'all' ? 'all spend' : `${escapeHtml(b.scope === 'agent' ? 'program' : b.scope)} ${escapeHtml(b.match)}`}</td>
            <td class="numeric">${formatMoney(r.spent_usd)}</td>
            <td class="numeric" data-sort-value="${escapeHtml(b.limit_usd)}">${formatMoney(b.limit_usd)} / ${escapeHtml(b.period)}</td>
            <td data-sort-value="${escapeHtml(r.percent)}">${usageBar(b.name, r.spent_usd, b.limit_usd, r.soft, r.hard)}</td>
            <td>${escapeHtml(describeAction(b, r.hard))}</td>
            <td data-sort-value="${new Date(r.reset).getTime()}">${escapeHtml(new Date(r.reset).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }))}</td>
            <td class="admin-actions">
                <button type="button" class="btn-ghost" data-edit-budget="${name}" aria-label="Edit ${name}">Edit</button>
                <button type="button" class="btn-ghost btn-danger" data-delete-budget="${name}" aria-label="Delete ${name}">Delete</button>
            </td>
        </tr>`;
    }).join('') : '<tr><td colspan="8" class="empty-cell">No proxy budgets yet. Add one below.</td></tr>';
}

function describeAction(b, hard) {
    const at = hard === 100 ? '' : ` at ${hard}%`;
    if (b.action !== 'throttle') return b.action + at;
    const t = b.throttle || {};
    const how = [];
    if (t.delay) how.push(`wait ${t.delay}`);
    if (t.max_per_minute) how.push(`${t.max_per_minute} a minute`);
    return `throttle${at}: ${how.join(', ')}`;
}

// durationSeconds reads a Go duration such as "1m30s" or "150ms".
export function durationSeconds(text) {
    const unit = { h: 3600, m: 60, s: 1, ms: 1e-3, us: 1e-6, 'µs': 1e-6, ns: 1e-9 };
    let sum = 0;
    for (const m of String(text || '').matchAll(/([\d.]+)(ms|us|µs|ns|h|m|s)/g)) sum += Number(m[1]) * unit[m[2]];
    return Number(sum.toFixed(9));
}

// fillBudgetForm puts a budget in the form, or empties it for a new one.
function fillBudgetForm(b) {
    const set = (field, v) => { document.getElementById(`proxy-budget-${field}`).value = v == null ? '' : v; };
    budgetEdit = b ? { original: b.name, revision: budgetsDoc.proxy.revision } : null;
    const v = b || { period: 'day', scope: 'all', action: 'alert' };
    const t = v.throttle || {};
    set('name', v.name);
    set('limit', v.limit_usd);
    set('period', v.period);
    set('scope', v.scope);
    set('match', v.match);
    set('action', v.action);
    set('soft', v.soft_percent);
    set('hard', v.hard_percent || '');
    set('delay', t.delay ? durationSeconds(t.delay) : '');
    set('rate', t.max_per_minute || '');
    document.getElementById('proxy-budget-title').textContent = b ? `Edit ${b.name}` : 'Add a budget';
    document.getElementById('proxy-budget-submit').textContent = b ? 'Save changes' : 'Add budget';
    document.getElementById('proxy-budget-cancel').hidden = !b;
    showBudgetError('proxy-budget-error', '');
    syncBudgetForm();
}

// focusBudgetForm moves focus to the form's heading: a screen reader then says
// what the form is for, and focus is not lost with the button just pressed.
function focusBudgetForm() {
    document.getElementById('proxy-budget-title').focus();
}

// syncBudgetForm shows only the fields the chosen scope and action use.
function syncBudgetForm() {
    const scope = budgetScopes[document.getElementById('proxy-budget-scope').value];
    document.getElementById('proxy-budget-match-field').hidden = !scope;
    document.getElementById('proxy-budget-match').required = !!scope;
    document.getElementById('proxy-budget-throttle').hidden = document.getElementById('proxy-budget-action').value !== 'throttle';
    if (!scope) return;
    document.getElementById('proxy-budget-match-label').textContent = scope.label;
    document.getElementById('proxy-budget-match-hint').textContent = scope.hint;
    // The filter bar already lists the names this server knows.
    const known = scope.names && document.getElementById(scope.names);
    document.getElementById('proxy-budget-matches').innerHTML = Array.from(known && known.options || [])
        .filter(o => o.value).map(o => `<option value="${escapeHtml(o.value)}">`).join('');
}

function readBudgetForm() {
    const get = field => document.getElementById(`proxy-budget-${field}`).value.trim();
    const b = { name: get('name'), period: get('period'), scope: get('scope'), limit_usd: Number(get('limit')), action: get('action') };
    if (b.scope !== 'all') b.match = get('match');
    if (get('soft') !== '') b.soft_percent = Number(get('soft'));
    if (get('hard') !== '') b.hard_percent = Number(get('hard'));
    if (b.action === 'throttle') {
        b.throttle = {};
        if (Number(get('delay')) > 0) b.throttle.delay = get('delay') + 's';
        if (Number(get('rate')) > 0) b.throttle.max_per_minute = Number(get('rate'));
    }
    return b;
}

// changeBudget posts one change and draws the result. A refusal is shown in
// the error element and leaves the form as it was typed.
async function changeBudget(body, errorId, done) {
    showBudgetError(errorId, '');
    let refused = '';
    try {
        await window.dashdPost(budgetsUrl, body);
    } catch (err) {
        refused = err.message;
    }
    await loadBudgets();
    if (refused) {
        showBudgetError(errorId, 'Not saved: ' + refused);
        // The list now shows the current budgets, so saving again is a choice
        // made knowing them.
        if (budgetEdit && budgetsDoc) budgetEdit.revision = budgetsDoc.proxy.revision;
        return false;
    }
    if (window.showDashdToast) window.showDashdToast(done);
    return true;
}

const softBudgetOf = period => (budgetsDoc && budgetsDoc.soft || []).find(b => b.period === period) || {};

export function setupBudgets() {
    const form = document.getElementById('proxy-budget-form');
    if (!form || !form.addEventListener) return;
    fillBudgetForm(null);
    document.getElementById('proxy-budget-scope').addEventListener('change', syncBudgetForm);
    document.getElementById('proxy-budget-action').addEventListener('change', syncBudgetForm);
    document.getElementById('proxy-budget-cancel').addEventListener('click', () => {
        fillBudgetForm(null);
        focusBudgetForm();
    });
    form.addEventListener('submit', async event => {
        event.preventDefault();
        const b = readBudgetForm();
        const ok = await changeBudget({
            action: 'save', budget: b,
            original: budgetEdit ? budgetEdit.original : '',
            revision: budgetEdit ? budgetEdit.revision : budgetsDoc && budgetsDoc.proxy.revision,
        }, 'proxy-budget-error', budgetEdit ? 'Budget saved' : 'Budget added');
        if (ok) fillBudgetForm(null);
    });
    ['day', 'month'].forEach(period => {
        document.getElementById(`soft-${period}-form`).addEventListener('submit', event => {
            event.preventDefault();
            const limit = Number(document.getElementById(`soft-${period}-limit`).value);
            changeBudget({ action: 'soft', period, limit_usd: limit, was_usd: softBudgetOf(period).stored_usd || 0 }, 'soft-budgets-error', 'Budget saved');
        });
    });
    document.addEventListener('click', event => {
        const t = event.target.closest && event.target.closest('button');
        if (!t || !t.dataset) return;
        const d = t.dataset;
        if (d.softRemove) {
            changeBudget({ action: 'soft', period: d.softRemove, limit_usd: 0, was_usd: softBudgetOf(d.softRemove).stored_usd || 0 }, 'soft-budgets-error', 'Budget removed')
                .then(ok => { if (ok) document.getElementById(`soft-${d.softRemove}-limit`).focus(); });
        } else if (d.editBudget) {
            const row = budgetsDoc.proxy.budgets.find(r => r.budget.name === d.editBudget);
            if (!row) return;
            fillBudgetForm(row.budget);
            focusBudgetForm();
        } else if (d.deleteBudget) {
            if (!window.confirm(`Delete the budget ${d.deleteBudget}? A proxy reading this file stops enforcing it.`)) return;
            changeBudget({ action: 'delete', original: d.deleteBudget, revision: budgetsDoc.proxy.revision }, 'proxy-budgets-error', 'Budget deleted')
                .then(ok => {
                    if (!ok) return;
                    if (budgetEdit && budgetEdit.original === d.deleteBudget) fillBudgetForm(null);
                    focusBudgetForm();
                });
        }
    });
}
