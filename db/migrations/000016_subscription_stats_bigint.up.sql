-- Record counts outgrew INTEGER: the intraday subscription holds billions of rows.
ALTER TABLE subscriptions
    ALTER COLUMN total_records TYPE BIGINT,
    ALTER COLUMN num_records_last_import TYPE BIGINT,
    ALTER COLUMN total_securities TYPE BIGINT,
    ALTER COLUMN num_securities_last_import TYPE BIGINT;
