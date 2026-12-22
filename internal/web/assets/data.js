// The payload the Go template injects as window.dashboardData. app.js replaces
// its contents in place on a filter change, then runs dashdRefreshers.

export const dashboardData = window.dashboardData || {};

export function refillArray(target, values) {
    target.length = 0;
    (values || []).forEach(v => target.push(v));
}
