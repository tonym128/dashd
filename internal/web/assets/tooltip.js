// The chart tooltip.

export function setupChartTooltip() {
    // Touch- and hover-friendly chart tooltip for Daily Spending & Activity bars
    const tipEl = document.getElementById('chart-tooltip');
    if (tipEl && document.addEventListener) {
        const showTip = (target, clientX, clientY) => {
            const text = target && target.getAttribute ? target.getAttribute('title') : '';
            if (!text) return;
            tipEl.textContent = text;
            tipEl.hidden = false;
            const vw = (typeof window !== 'undefined' && window.innerWidth) || 375;
            const x = Math.min(Math.max(10, clientX + 12), vw - 270);
            const y = Math.max(10, clientY - 38);
            tipEl.style.left = x + 'px';
            tipEl.style.top = y + 'px';
        };
        const hideTip = () => { tipEl.hidden = true; };

        ['daily-chart-content', 'activity-chart'].forEach(id => {
            const host = document.getElementById(id);
            if (!host || !host.addEventListener) return;
            host.addEventListener('mouseover', e => {
                const bar = e.target.closest('.bar-segment, .activity-bar, .activity-col');
                if (bar) showTip(bar, e.clientX || 20, e.clientY || 80);
            });
            host.addEventListener('mousemove', e => {
                if (tipEl.hidden) return;
                const bar = e.target.closest('.bar-segment, .activity-bar, .activity-col');
                if (bar) showTip(bar, e.clientX || 20, e.clientY || 80);
            });
            host.addEventListener('mouseout', hideTip);
            host.addEventListener('pointerdown', e => {
                const bar = e.target.closest('.bar-segment, .activity-bar, .activity-col');
                if (bar) showTip(bar, e.clientX || 20, e.clientY || 80);
                else hideTip();
            });
        });
    }
}
