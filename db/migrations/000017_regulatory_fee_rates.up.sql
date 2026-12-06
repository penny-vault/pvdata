-- Regulatory fees charged on sales of exchange-listed securities, read by
-- pvbt's simulated broker. Each row is the rate in effect from its
-- effective_date until the next row's.

-- SEC Section 31 fee, in dollars per $1,000,000 of sale proceeds.
CREATE TABLE sec_fee_rates (
    effective_date      DATE PRIMARY KEY,
    dollars_per_million NUMERIC NOT NULL CHECK (dollars_per_million >= 0),
    source_url          TEXT NOT NULL
);

-- FINRA Trading Activity Fee on sales of covered equity securities, per
-- share sold, capped per trade.
CREATE TABLE finra_taf_rates (
    effective_date DATE PRIMARY KEY,
    per_share      NUMERIC NOT NULL CHECK (per_share >= 0),
    max_per_trade  NUMERIC NOT NULL CHECK (max_per_trade >= 0),
    source_url     TEXT NOT NULL
);

INSERT INTO sec_fee_rates (effective_date, dollars_per_million, source_url) VALUES
    ('2026-04-04', 20.60, 'https://www.sec.gov/rules-regulations/fee-rate-advisories/2026-2');

INSERT INTO finra_taf_rates (effective_date, per_share, max_per_trade, source_url) VALUES
    ('2026-01-01', 0.000195, 9.79, 'https://www.finra.org/rules-guidance/rule-filings/sr-finra-2024-019/fee-adjustment-schedule');
