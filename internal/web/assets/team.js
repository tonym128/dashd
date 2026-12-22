// The Team view: developers and repositories, as this viewer may see them.

import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { emptyRow } from './datatable.js';
import { formatCompactNumber } from './format.js';
import { currentFilterParams } from './links.js';

// Fetched rather than embedded: it is only drawn when the Team view is open.
export async function loadTeam() {
    const devBody = document.getElementById('team-developers-tbody');
    const repoBody = document.getElementById('team-repos-tbody');
    if (!devBody || !repoBody) return;
    let doc;
    try {
        const resp = await fetch('/api/team?' + currentFilterParams().toString(), { headers: { 'Accept': 'application/json' } });
        if (!resp.ok) throw new Error('status ' + resp.status);
        doc = await resp.json();
    } catch (err) {
        devBody.innerHTML = emptyRow(7, 'Could not load team usage: ' + escapeHtml(String(err)));
        return;
    }
    renderTeam(doc);
}

function renderTeam(doc) {
    const devBody = document.getElementById('team-developers-tbody');
    const repoBody = document.getElementById('team-repos-tbody');
    if (!devBody || !repoBody || !doc) return;
    const pct = v => `${(Number(v) || 0).toFixed(1)}%`;
    const devLink = name => `<a href="/?developer=${encodeURIComponent(name)}">${escapeHtml(name)}</a>`;
    const rows = (doc.developers || []).map(d => `
        <tr>
            <td>${devLink(d.name)}${d.you ? ' <span class="badge">you</span>' : ''}${d.shared ? '' : ' <span class="badge" title="Only you and admins see this row">private</span>'}</td>
            <td class="numeric">${formatCompactNumber(d.sessions)}</td>
            <td class="numeric">${formatCompactNumber(d.calls)}</td>
            <td class="numeric">${formatCompactNumber(d.total_tokens)}</td>
            <td class="numeric">${formatCompactNumber(d.projects)}</td>
            <td class="numeric"><span class="cost">${formatMoney(Number(d.cost_usd) || 0)}</span></td>
            <td class="numeric">${pct(d.pct)}</td>
        </tr>`);
    const group = (label, g, note) => g && g.calls > 0 ? `
        <tr class="muted">
            <td title="${escapeHtml(note)}">${escapeHtml(label)}</td>
            <td class="numeric">${formatCompactNumber(g.sessions)}</td>
            <td class="numeric">${formatCompactNumber(g.calls)}</td>
            <td class="numeric">–</td><td class="numeric">–</td>
            <td class="numeric"><span class="cost">${formatMoney(Number(g.cost_usd) || 0)}</span></td>
            <td class="numeric">${pct(g.pct)}</td>
        </tr>` : '';
    const priv = doc.private || {};
    rows.push(group(`Private (${priv.developers || 0} developer${priv.developers === 1 ? '' : 's'})`, priv,
        'Developers who have not chosen to share: counted, not named'));
    rows.push(group('Unattributed', doc.unattributed, 'Usage pushed without a developer'));
    const html = rows.join('');
    devBody.innerHTML = html.trim() ? html : emptyRow(7, 'No usage in this view.');

    const repos = doc.repos || [];
    repoBody.innerHTML = repos.length ? repos.map(r => `
        <tr>
            <td title="${escapeHtml(r.repo)}">${escapeHtml(r.repo)}${r.from_git ? '' : ' <span class="badge" title="No git remote known: the project directory">dir</span>'}</td>
            <td class="numeric">${formatCompactNumber(r.sessions)}</td>
            <td class="numeric">${formatCompactNumber(r.calls)}</td>
            <td class="numeric">${formatCompactNumber(r.developers)}</td>
            <td>${(r.top_developers || []).map(t => `${devLink(t.name)} ${formatMoney(Number(t.cost_usd) || 0)}`).join(', ')}</td>
            <td class="numeric"><span class="cost">${formatMoney(Number(r.cost_usd) || 0)}</span></td>
            <td class="numeric">${pct(r.pct)}</td>
        </tr>`).join('') : emptyRow(7, 'No usage in this view.');

    const badge = document.getElementById('team-badge');
    if (badge) badge.textContent = doc.viewer && doc.viewer.admin ? 'admin: every developer shown' : '';
    const sharing = document.getElementById('team-sharing');
    const toggle = document.getElementById('team-share-toggle');
    if (sharing && toggle) {
        const mine = doc.viewer && doc.viewer.developer;
        sharing.hidden = !mine;
        toggle.checked = !!(doc.viewer && doc.viewer.sharing);
    }
}

function setupTeamSharing() {
    const toggle = document.getElementById('team-share-toggle');
    if (!toggle || !toggle.addEventListener) return;
    toggle.addEventListener('change', async () => {
        try {
            const resp = await fetch('/api/me/sharing', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Dashd-Request': '1' },
                body: JSON.stringify({ share: toggle.checked }),
            });
            if (!resp.ok) throw new Error('status ' + resp.status);
            if (typeof window !== 'undefined' && typeof window.showDashdToast === 'function') {
                window.showDashdToast(toggle.checked ? 'Your usage is now shared with the team' : 'Your usage is now private');
            }
            loadTeam();
        } catch (err) {
            toggle.checked = !toggle.checked;
            if (typeof window !== 'undefined' && typeof window.showDashdToast === 'function') {
                window.showDashdToast('Could not change sharing');
            }
        }
    });
}

export function setupTeam() {
    setupTeamSharing();
    dashdRefreshers.push(() => {
        const teamSection = document.getElementById('team-section');
        if (teamSection && teamSection.classList && !teamSection.classList.contains('is-hidden')) loadTeam();
    });
}
