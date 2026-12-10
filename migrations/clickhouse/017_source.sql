-- source is the click parameter, the same kind of column as site.
-- Existing rows stay empty. The column is not a counter and is not zero.
ALTER TABLE emtds.events
	ADD COLUMN IF NOT EXISTS source String DEFAULT '';

ALTER TABLE emtds.conversions
	ADD COLUMN IF NOT EXISTS source String DEFAULT '';
