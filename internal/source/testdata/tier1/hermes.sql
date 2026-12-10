CREATE TABLE sessions (id TEXT PRIMARY KEY, source TEXT, model TEXT, billing_provider TEXT, started_at REAL, ended_at REAL,
  message_count INTEGER, input_tokens INTEGER, output_tokens INTEGER, cache_read_tokens INTEGER, cache_write_tokens INTEGER,
  reasoning_tokens INTEGER, estimated_cost_usd REAL, actual_cost_usd REAL);
INSERT INTO sessions VALUES ('herm-1', 'cli', 'claude-sonnet-4-5', 'anthropic', 1794380000.5, 1794380600.0, 12, 8000, 1200, 30000, 2000, 300, 0.12, NULL);
INSERT INTO sessions VALUES ('herm-2', 'telegram', 'gpt-5', 'openai', 1794390000.0, NULL, 2, 500, 100, 0, 0, 0, 0.001, NULL);
