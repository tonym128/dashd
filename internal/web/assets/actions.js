// Clicks and key presses on rendered rows, delegated from the document.

import { toggleProjectRow } from './projects.js';
import { copyResumeCommand } from './resume.js';
import { toggleSessionGroup } from './sessions.js';

// Every clickable cell is wired by delegation from a data- attribute rather than
// by an inline onclick. Two reasons, one of them security: an inline handler is
// a script block that a Content-Security-Policy can only allow with
// 'unsafe-inline', which would also allow a handler an injected attribute
// managed to add; and it puts a value inside a JS string inside an HTML
// attribute, which is a quoting problem waiting for the first value with a
// quote in it. The id passed to the handlers is generated here rather than read
// from a log, but the data- attribute costs nothing and keeps that true.
export function setupDelegatedActions() {
    document.addEventListener('click', event => {
        const btn = event.target.closest('[data-copy-resume]');
        if (btn) {
            copyResumeCommand(btn);
            return;
        }
        if (event.target.closest('[data-reload]')) {
            location.reload();
            return;
        }
        const groupRow = event.target.closest('[data-group-project]');
        if (groupRow) {
            toggleSessionGroup(groupRow);
            return;
        }
        const row = event.target.closest('[data-toggle-project]');
        if (row) {
            toggleProjectRow(row.dataset.toggleProject, row);
        }
    });
    // The project disclosure is a click target that a keyboard must also be
    // able to operate. Enter and Space both activate it; Space must not scroll.
    document.addEventListener('keydown', event => {
        if (event.key !== 'Enter' && event.key !== ' ') return;
        const groupRow = event.target.closest('[data-group-project]');
        if (groupRow) {
            event.preventDefault();
            toggleSessionGroup(groupRow);
            return;
        }
        const row = event.target.closest('[data-toggle-project]');
        if (!row) return;
        event.preventDefault();
        toggleProjectRow(row.dataset.toggleProject, row);
    });
}
