CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB);
CREATE TABLE cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB);
INSERT INTO cursorDiskKV VALUES ('composerData:comp-1', '{"composerId":"comp-1","createdAt":1794500000000,"modelConfig":{"modelName":"claude-4.5-sonnet"}}');
INSERT INTO cursorDiskKV VALUES ('bubbleId:comp-1:b-user', '{"type":1,"text":"hello","tokenCount":{"inputTokens":0,"outputTokens":0}}');
INSERT INTO cursorDiskKV VALUES ('bubbleId:comp-1:b-ai-1', '{"type":2,"createdAt":"2026-11-15T10:00:05.000Z","tokenCount":{"inputTokens":7000,"outputTokens":350}}');
INSERT INTO cursorDiskKV VALUES ('bubbleId:comp-1:b-ai-2', '{"type":2,"tokenCount":{"inputTokens":0,"outputTokens":0}}');
INSERT INTO cursorDiskKV VALUES ('bubbleId:comp-1:b-ai-3', '{"type":2,"createdAt":"2026-11-15T10:01:00.000Z","modelInfo":{"modelName":"gpt-5"},"tokenCount":{"inputTokens":2000,"outputTokens":100}}');
INSERT INTO cursorDiskKV VALUES ('bubbleId:comp-1:b-bad', 'not json');
