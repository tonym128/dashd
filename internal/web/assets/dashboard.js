// The dashboard's entry point: sets up each part of the page, in order.
//
// Each view or control is its own ES module exporting a setup function that
// wires its controls, registers its refresher and draws it. Modules do nothing
// to the page when they are merely imported, so what happens at load, and in
// which order, is the list below. To add a part, add its module and a line here;
// the server embeds and serves every assets/*.js.
//
// Shared: util.js (escaping, money, styles), data.js (the page's payload),
// format.js, links.js and datatable.js. Imports must not form a cycle, and
// top-level names must be unique across modules, because the Go tests run them
// joined into one script (jsdom_test.go).

import { setupChartNotes } from './notes.js';
import { setupDailySpending } from './daily.js';
import { setupDelegatedActions } from './actions.js';
import { setupProjects } from './projects.js';
import { setupSessions } from './sessions.js';
import { setupProviders } from './providers.js';
import { setupModels } from './models.js';
import { setupTools } from './tools.js';
import { setupSubagents } from './subagents.js';
import { setupEfficiency } from './efficiency.js';
import { setupTeam } from './team.js';
import { setupLeaderboard } from './leaderboard.js';
import { setupPlanAdvice } from './planadvice.js';
import { setupCommits } from './commits.js';
import { setupCompare } from './compare.js';
import { setupActivity } from './activity.js';
import { setupHeatmap } from './heatmap.js';
import { setupToast } from './toast.js';
import { setupTheme } from './theme.js';
import { setupViews, setupBreakdownTabs } from './views.js';
import { setupFilters } from './filters.js';
import { setupShortcuts } from './shortcuts.js';
import { setupMachines } from './machines.js';
import { setupFreshness } from './freshness.js';
import { setupCompactTables } from './compact.js';
import { setupChartTooltip } from './tooltip.js';
import { setupInsights } from './insights.js';
import { setupBudgets } from './budgets.js';

setupChartNotes();
setupDailySpending();
setupDelegatedActions();
setupProjects();
setupSessions();
setupProviders();
setupModels();
setupTools();
setupSubagents();
setupEfficiency();
setupTeam();
setupLeaderboard();
setupPlanAdvice();
setupCommits();
setupCompare();
setupActivity();
setupHeatmap();
setupToast();
setupTheme();
setupBudgets();
setupViews();
setupBreakdownTabs();
setupFilters();
setupShortcuts();
setupMachines();
setupFreshness();
setupCompactTables();
setupChartTooltip();
setupInsights();
