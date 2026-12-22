// The compact tables toggle.

export function setupCompactTables() {
    // Compact table columns toggle (defaults to on for narrow mobile viewports)
    const compactBtn = document.getElementById('compact-tables-toggle');
    function setCompactTables(on) {
        if (document.body && document.body.classList) {
            document.body.classList.toggle('compact-tables', on);
        }
        if (compactBtn) {
            compactBtn.classList.toggle('is-active', on);
            compactBtn.setAttribute('aria-pressed', on ? 'true' : 'false');
        }
    }
    let compactOn = false;
    try {
        const storedCompact = localStorage.getItem('dashd:compact');
        if (storedCompact !== null) {
            compactOn = storedCompact === '1';
        } else if (typeof window !== 'undefined' && window.innerWidth > 0 && window.innerWidth <= 640) {
            compactOn = true;
        }
    } catch (_) {}
    setCompactTables(compactOn);
    if (compactBtn && compactBtn.addEventListener) {
        compactBtn.addEventListener('click', () => {
            compactOn = !compactOn;
            try { localStorage.setItem('dashd:compact', compactOn ? '1' : '0'); } catch (_) {}
            setCompactTables(compactOn);
        });
    }
}
