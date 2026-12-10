// The Admin view: tokens, single sign-on users, developers and the server's
// state. Loaded only for admins; every change goes through dashdPost, which
// sends the header cookie-authenticated changes require.
(function () {
    'use strict';
    const $ = id => document.getElementById(id);
    const esc = v => (typeof escapeHtml === 'function' ? escapeHtml(String(v == null ? '' : v)) : String(v));
    const toast = msg => { if (typeof window.showDashdToast === 'function') window.showDashdToast(msg); };
    const day = ts => ts ? new Date(ts * 1000).toLocaleDateString() : '–';
    const when = ts => ts ? new Date(ts * 1000).toLocaleString() : 'never';
    const bytes = n => {
        if (!n) return '–';
        const units = ['B', 'KB', 'MB', 'GB', 'TB'];
        let i = 0;
        while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
        return n.toFixed(i ? 1 : 0) + ' ' + units[i];
    };
    let data = null;
    let loading = false;

    async function load() {
        if (loading) return;
        loading = true;
        try {
            const resp = await fetch('/api/admin/overview', { headers: { 'Accept': 'application/json' } });
            if (!resp.ok) throw new Error('status ' + resp.status);
            data = await resp.json();
            render();
        } catch (err) {
            const box = $('admin-server');
            if (box) box.innerHTML = `<div class="admin-card"><p class="scan-error">Could not load: ${esc(err.message)}</p></div>`;
        } finally {
            loading = false;
        }
    }
    window.dashdLoadAdmin = load;

    function render() {
        renderServer();
        renderTokens();
        renderUsers();
        renderDevelopers();
    }

    function renderServer() {
        const you = $('admin-you');
        const me = data.you || {};
        if (you) {
            you.textContent = me.method === 'sso' ? `you: ${me.email}`
                : me.method === 'token' ? 'you: admin token' : 'open (this machine)';
        }
        const s = data.server || {};
        const a = data.auth || {};
        const sso = a.sso;
        const signIn = [];
        if (a.static_tokens && a.static_tokens.length) signIn.push('static tokens: ' + a.static_tokens.join(', '));
        const live = (data.tokens || []).filter(t => !t.revoked_at);
        if (live.length) signIn.push(`${live.length} issued token${live.length === 1 ? '' : 's'}`);
        if (sso) signIn.push('single sign-on');
        const box = $('admin-server');
        if (!box) return;
        box.innerHTML = `
            <div class="admin-card">
                <h3>dashd ${esc(s.version || 'dev')}</h3>
                <p>Schema v${esc(s.schema)} · database ${esc(bytes(s.db_bytes))}</p>
                <p>Up since ${esc(when(s.started_at))}</p>
                <p>Ingest ${s.ingest ? 'accepted' : 'off unless an issued token pushes'}</p>
            </div>
            <div class="admin-card">
                <h3>Sign-in</h3>
                <p>${signIn.length ? esc(signIn.join(' · ')) : 'None: the dashboard is open, and admin actions are allowed only from this machine.'}</p>
                ${sso ? `<p>Provider: <code>${esc(sso.issuer)}</code> (“${esc(sso.name)}”), sessions last ${esc(sso.session_ttl)}.</p>
                <p>Always admin: ${sso.admins && sso.admins.length ? esc(sso.admins.join(', ')) : 'nobody'}.</p>
                <p>Anyone verified at: ${sso.allowed_domains && sso.allowed_domains.length ? esc(sso.allowed_domains.join(', ')) : 'no domain (only the users below)'}.</p>`
                : '<p>Single sign-on is off. Start the server with <code>-oidc-issuer</code>, <code>-oidc-client-id</code> and <code>-oidc-admins</code> to turn it on.</p>'}
            </div>`;
    }

    function renderTokens() {
        const body = $('admin-tokens-tbody');
        if (!body) return;
        const toks = data.tokens || [];
        body.innerHTML = toks.length ? toks.map(t => `
            <tr${t.revoked_at ? ' class="muted"' : ''}>
                <td><code>${esc(t.id)}</code></td>
                <td>${esc(t.role)}</td>
                <td>${esc(t.developer || '–')}</td>
                <td>${esc(t.machine || '–')}</td>
                <td>${esc(t.label)}</td>
                <td>${esc(day(t.created_at))}</td>
                <td>${t.revoked_at ? 'revoked ' + esc(day(t.revoked_at)) : 'live'}</td>
                <td>${t.revoked_at ? '' : `<button type="button" class="btn-ghost btn-danger" data-revoke-token="${esc(t.id)}">Revoke</button>`}</td>
            </tr>`).join('') : '<tr><td colspan="8" class="muted">No tokens issued.</td></tr>';
    }

    function renderUsers() {
        const sso = data.auth && data.auth.sso;
        const note = $('admin-sso-note');
        const badge = $('admin-sso-badge');
        if (badge) badge.textContent = sso ? sso.name : 'off';
        if (note) {
            note.textContent = sso
                ? 'People who may sign in with single sign-on. A user is tied to the first provider account that signs in with their email; Reset lets a new account in. Disabling a user signs them out at once.'
                : 'Single sign-on is off, so these users cannot sign in yet. You can still add them ahead of turning it on.';
        }
        const body = $('admin-users-tbody');
        if (!body) return;
        const users = data.users || [];
        body.innerHTML = users.length ? users.map(u => `
            <tr${u.disabled ? ' class="muted"' : ''}>
                <td>${esc(u.email)}</td>
                <td>${esc(u.name || '–')}</td>
                <td><select data-user-role="${esc(u.email)}" aria-label="Role for ${esc(u.email)}">
                    <option value="read"${u.role === 'read' ? ' selected' : ''}>read</option>
                    <option value="admin"${u.role === 'admin' ? ' selected' : ''}>admin</option></select></td>
                <td>${esc(u.developer || '–')}</td>
                <td>${esc(when(u.last_login))}</td>
                <td class="numeric">${esc(u.sessions)}</td>
                <td>${u.disabled ? 'disabled' : 'active'}</td>
                <td class="admin-actions">
                    <button type="button" class="btn-ghost" data-user-toggle="${esc(u.email)}">${u.disabled ? 'Enable' : 'Disable'}</button>
                    ${u.sessions ? `<button type="button" class="btn-ghost" data-user-signout="${esc(u.email)}">Sign out</button>` : ''}
                    <button type="button" class="btn-ghost" data-user-reset="${esc(u.email)}" title="Accept the next provider account that signs in with this email">Reset</button>
                    <button type="button" class="btn-ghost btn-danger" data-user-delete="${esc(u.email)}">Remove</button>
                </td>
            </tr>`).join('') : '<tr><td colspan="8" class="muted">No users yet.</td></tr>';
    }

    function renderDevelopers() {
        const body = $('admin-developers-tbody');
        if (!body) return;
        const devs = data.developers || [];
        body.innerHTML = devs.length ? devs.map(d => `
            <tr>
                <td><a href="/?developer=${encodeURIComponent(d.name)}#team">${esc(d.name)}</a></td>
                <td>${d.share ? 'shared with the team' : 'private'}</td>
                <td><button type="button" class="btn-ghost" data-dev-share="${esc(d.name)}" data-share="${d.share ? '0' : '1'}">${d.share ? 'Make private' : 'Share'}</button></td>
            </tr>`).join('') : '<tr><td colspan="3" class="muted">No developers yet.</td></tr>';
    }

    const userByEmail = email => (data.users || []).find(u => u.email === email);

    async function change(url, body, done) {
        try {
            const res = await window.dashdPost(url, body);
            if (done) toast(done);
            await load();
            return res;
        } catch (err) {
            toast(err.message);
            return null;
        }
    }

    const tokenForm = $('admin-token-form');
    if (tokenForm) {
        tokenForm.addEventListener('submit', async event => {
            event.preventDefault();
            const role = $('admin-token-role').value;
            const res = await change('/api/admin/tokens', {
                action: 'create', role,
                developer: $('admin-token-developer').value.trim(),
                machine: $('admin-token-machine').value.trim(),
                label: $('admin-token-label').value.trim(),
            }, `Issued a ${role} token`);
            if (res && res.secret) {
                $('admin-token-secret').hidden = false;
                $('admin-token-secret-value').value = res.secret;
                $('admin-token-secret-value').select();
                tokenForm.reset();
            }
        });
    }
    const copy = $('admin-token-copy');
    if (copy) {
        copy.addEventListener('click', async () => {
            const v = $('admin-token-secret-value').value;
            try { await navigator.clipboard.writeText(v); toast('Copied'); } catch (_) { $('admin-token-secret-value').select(); }
        });
    }

    const userForm = $('admin-user-form');
    if (userForm) {
        userForm.addEventListener('submit', async event => {
            event.preventDefault();
            const email = $('admin-user-email').value.trim().toLowerCase();
            const existing = userByEmail(email);
            const dev = $('admin-user-developer').value.trim() || (existing ? existing.developer : email);
            const ok = await change('/api/admin/users', {
                action: 'save', email, role: $('admin-user-role').value,
                developer: dev.length <= 64 ? dev : '',
                disabled: existing ? existing.disabled : false,
            }, existing ? 'User updated' : 'User added');
            if (ok) userForm.reset();
        });
    }

    document.addEventListener('click', event => {
        const t = event.target.closest && event.target.closest('button');
        if (!t || !t.dataset) return;
        const d = t.dataset;
        if (d.revokeToken) {
            if (confirm(`Revoke ${d.revokeToken}? Anything using it stops working within seconds.`)) {
                change('/api/admin/tokens', { action: 'revoke', id: d.revokeToken }, 'Token revoked');
            }
        } else if (d.userToggle) {
            const u = userByEmail(d.userToggle);
            if (u) change('/api/admin/users', { action: 'save', email: u.email, role: u.role, developer: u.developer, disabled: !u.disabled },
                u.disabled ? 'User enabled' : 'User disabled and signed out');
        } else if (d.userSignout) {
            change('/api/admin/users', { action: 'signout', email: d.userSignout }, 'Signed out');
        } else if (d.userReset) {
            if (confirm(`Let the next account that signs in as ${d.userReset} take this user over?`)) {
                change('/api/admin/users', { action: 'reset', email: d.userReset }, 'Reset');
            }
        } else if (d.userDelete) {
            if (confirm(`Remove ${d.userDelete}? They are signed out at once.`)) {
                change('/api/admin/users', { action: 'delete', email: d.userDelete }, 'User removed');
            }
        } else if (d.devShare) {
            change('/api/admin/developers', { name: d.devShare, share: d.share === '1' },
                d.share === '1' ? `${d.devShare}'s usage is shared` : `${d.devShare}'s usage is private`);
        }
    });

    document.addEventListener('change', event => {
        const sel = event.target;
        if (!sel || !sel.dataset || !sel.dataset.userRole) return;
        const u = userByEmail(sel.dataset.userRole);
        if (!u) return;
        change('/api/admin/users', { action: 'save', email: u.email, role: sel.value, developer: u.developer, disabled: u.disabled }, 'Role changed')
            .then(res => { if (!res) sel.value = u.role; });
    });

    // The view may already be open (a #admin link) before this script ran.
    const consoleEl = $('admin-console');
    if (consoleEl && !consoleEl.classList.contains('is-hidden')) load();
})();
