CREATE TABLE sessions (id TEXT PRIMARY KEY, name TEXT, working_dir TEXT, created_at TIMESTAMP, updated_at TIMESTAMP,
  provider_name TEXT, model_config_json TEXT, accumulated_input_tokens INTEGER, accumulated_output_tokens INTEGER, accumulated_total_tokens INTEGER);
INSERT INTO sessions VALUES ('20261111_1', 'fix tests', '/home/testuser/gooseproj', '2026-11-11 08:00:00', '2026-11-11 08:30:00',
  'anthropic', '{"model_name":"claude-sonnet-4-5","context_limit":200000}', 12000, 1500, 13500);
INSERT INTO sessions VALUES ('20261111_2', 'empty', '/home/testuser/gooseproj', '2026-11-11 09:00:00', '2026-11-11 09:00:00',
  'openai', NULL, NULL, NULL, NULL);
