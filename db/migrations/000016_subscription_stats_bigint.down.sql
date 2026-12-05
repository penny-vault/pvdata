-- Fails if any count no longer fits in INTEGER, rather than losing it.
ALTER TABLE subscriptions
    ALTER COLUMN total_records TYPE INTEGER,
    ALTER COLUMN num_records_last_import TYPE INTEGER,
    ALTER COLUMN total_securities TYPE INTEGER,
    ALTER COLUMN num_securities_last_import TYPE INTEGER;
