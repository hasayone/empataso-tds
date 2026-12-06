-- auto_sale marks a sale the tracker wrote from the offer setting.
-- 0 is every other row. Existing parts keep 0; no table is rebuilt.
ALTER TABLE emtds.conversions
	ADD COLUMN IF NOT EXISTS auto_sale UInt8 DEFAULT 0;

-- The process creates postback_log when it is missing. A database that has not
-- started yet still accepts this file: the empty table is created first, then
-- the column is added. An existing log is left in place.
CREATE TABLE IF NOT EXISTS emtds.postback_log (
	ts DateTime DEFAULT now(),
	subid String,
	status LowCardinality(String),
	payout Float64,
	outcome LowCardinality(String),
	direction LowCardinality(String)
) ENGINE = MergeTree
PARTITION BY toYYYYMM(ts)
ORDER BY ts
TTL ts + INTERVAL 90 DAY;

ALTER TABLE emtds.postback_log
	ADD COLUMN IF NOT EXISTS auto_sale UInt8 DEFAULT 0;
