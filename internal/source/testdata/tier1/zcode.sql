CREATE TABLE session (id TEXT PRIMARY KEY, directory TEXT, title TEXT);
CREATE TABLE model_usage (id TEXT PRIMARY KEY, session_id TEXT, started_at INTEGER, model_id TEXT, provider_id TEXT,
  input_tokens INTEGER, output_tokens INTEGER, cache_creation_input_tokens INTEGER, cache_read_input_tokens INTEGER,
  computed_total_tokens INTEGER, status TEXT);
INSERT INTO session VALUES ('zs-1', '/home/testuser/zproj', 'demo');
INSERT INTO model_usage VALUES ('mu-1', 'zs-1', 1794400000000, 'glm-4.6', 'zai', 5000, 400, 0, 3000, 5400, 'completed');
INSERT INTO model_usage VALUES ('mu-2', 'zs-1', 1794400060000, 'glm-4.6', 'zai', 2000, 100, 500, 1000, 2100, 'completed');
INSERT INTO model_usage VALUES ('mu-3', 'zs-1', 1794400120000, 'glm-4.6', 'zai', 9999, 9999, 0, 0, 0, 'failed');
