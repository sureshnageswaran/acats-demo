-- =============================================================
-- ACATS demo — full seed for fresh XTDB 2.0 instance
--
-- Tables materialize on first INSERT (XTDB 2.0 is schemaless).
-- Order matters: cusip and firm before client/account before
-- external_identity before transfer.
--
-- Expected result after run:
--   firm: 3, client: 2, account: 2, external_identity: 4,
--   transfer: 2, cusip: 21
-- =============================================================


-- ---------- cusip ----------
-- Securities catalog. Referenced by transfer.asset_list.
-- 14 unrestricted equities + 3 Rule 144 restricted (used by 8847)
-- + 4 additional unrestricted equities including Ares Capital BDC (used by 8848).

INSERT INTO cusip (_id, asset_class, issuer, ticker, restriction) VALUES
  ('037833100', 'EQUITY', 'Apple Inc.',                      'AAPL',  'NONE'),
  ('594918104', 'EQUITY', 'Microsoft Corporation',           'MSFT',  'NONE'),
  ('02079K305', 'EQUITY', 'Alphabet Inc.',                   'GOOGL', 'NONE'),
  ('023135106', 'EQUITY', 'Amazon.com Inc.',                 'AMZN',  'NONE'),
  ('30303M102', 'EQUITY', 'Meta Platforms Inc.',             'META',  'NONE'),
  ('88160R101', 'EQUITY', 'Tesla Inc.',                      'TSLA',  'NONE'),
  ('67066G104', 'EQUITY', 'NVIDIA Corporation',              'NVDA',  'NONE'),
  ('46625H100', 'EQUITY', 'JPMorgan Chase & Co.',            'JPM',   'NONE'),
  ('060505104', 'EQUITY', 'Bank of America Corp.',           'BAC',   'NONE'),
  ('438516106', 'EQUITY', 'Honeywell International',         'HON',   'NONE'),
  ('166764100', 'EQUITY', 'Chevron Corporation',             'CVX',   'NONE'),
  ('931142103', 'EQUITY', 'Walmart Inc.',                    'WMT',   'NONE'),
  ('478160104', 'EQUITY', 'Johnson & Johnson',               'JNJ',   'NONE'),
  ('17275R102', 'EQUITY', 'Cisco Systems Inc.',              'CSCO',  'NONE'),
  ('R144000A1', 'EQUITY', 'Privatus Holdings Inc.',          'PRVT1', 'RULE_144'),
  ('R144000B2', 'EQUITY', 'Meridian Capital Pre-IPO',        'PRVT2', 'RULE_144'),
  ('R144000C3', 'EQUITY', 'Cascade Ventures LLC',            'PRVT3', 'RULE_144'),
  ('084670702', 'EQUITY', 'Berkshire Hathaway Inc. Class B', 'BRK.B', 'NONE'),
  ('92826C839', 'EQUITY', 'Visa Inc.',                       'V',     'NONE'),
  ('437076102', 'EQUITY', 'Home Depot Inc.',                 'HD',    'NONE'),
  ('04010L103', 'EQUITY', 'Ares Capital Corporation',        'ARCC',  'NONE');


-- ---------- firm ----------
-- ACATS participants. Grid Dynamics is the receiving firm in the demo;
-- Schwab and Fidelity are the two delivering firms across 8847 and 8848.

INSERT INTO firm (_id, legal_name, display_name, broker_code, role) VALUES
  ('FIRM-GRIDDYN',  'Grid Dynamics Wealth Management', 'Grid Dynamics', 'BROKER-RCV-002', 'INTERNAL'),
  ('FIRM-SCHWAB',   'Charles Schwab & Co., Inc.',      'Schwab',        'BROKER-DLV-001', 'EXTERNAL'),
  ('FIRM-FIDELITY', 'Fidelity Brokerage Services LLC', 'Fidelity',      'BROKER-DLV-002', 'EXTERNAL');


-- ---------- client ----------
-- Internal client master. One row per real client at Grid Dynamics.

INSERT INTO client (_id, legal_name, tax_id, client_type, status) VALUES
  ('CLI-000142', 'Margaret Chen',  '334-63-4521', 'TRUST',      'ACTIVE'),
  ('CLI-000143', 'David Peterson', '412-88-7193', 'INDIVIDUAL', 'ACTIVE');


-- ---------- account ----------
-- Internal account master. One row per account at Grid Dynamics.

INSERT INTO account (_id, client_id, account_type, portfolio_name, status) VALUES
  ('ACC-000847', 'CLI-000142', 'TRUST',      'Chen Family Trust - Growth', 'ACTIVE'),
  ('ACC-000848', 'CLI-000143', 'INDIVIDUAL', 'Peterson Rollover',          'ACTIVE');


-- ---------- external_identity ----------
-- How external firms know our clients/accounts.
--
-- Margaret Chen: Grid Dynamics and Schwab agree on the name (happy path).
-- David Peterson: Grid Dynamics has 'David Peterson' (phonetic spelling
-- captured at onboarding); Fidelity's records have 'David Pedersohn'
-- (legal spelling). This mismatch triggers the FINRA 11870 validation
-- rejection that drives the saga unwind in 8848.

INSERT INTO external_identity
  (_id, internal_client_id, internal_account_id, external_firm_id, external_account, external_name, external_tax_id)
VALUES
  ('EID-0001', 'CLI-000142', 'ACC-000847', 'FIRM-GRIDDYN',  'ACCT-RCV-8943', 'Margaret Chen',   '334-63-4521'),
  ('EID-0002', 'CLI-000142', NULL,         'FIRM-SCHWAB',   'ACCT-DLV-4471', 'Margaret Chen',   '334-63-4521'),
  ('EID-0003', 'CLI-000143', 'ACC-000848', 'FIRM-GRIDDYN',  'ACCT-RCV-8944', 'David Peterson',  '412-88-7193'),
  ('EID-0004', 'CLI-000143', NULL,         'FIRM-FIDELITY', 'ACCT-DLV-7782', 'David Pedersohn', '412-88-7193');


-- ---------- transfer ----------
-- Two PENDING transfers, both representing NSCC's morning handoff.
--
-- 8847: Margaret Chen, Schwab -> Grid Dynamics, 17 CUSIPs (14 equities
--       + 3 Rule 144). Happy path / bitemporal replay scenario.
--
-- 8848: David Peterson, Fidelity -> Grid Dynamics, 8 CUSIPs (7 equities
--       + Ares Capital BDC). Saga unwind scenario — fails on name mismatch
--       at delivering-firm validation.

INSERT INTO transfer
  (_id, internal_client_id, internal_account_id, delivering_firm_id, receiving_firm_id, asset_list, state, transfer_type)
VALUES
  ('ACATS-TRF-8847',
   'CLI-000142', 'ACC-000847',
   'FIRM-SCHWAB', 'FIRM-GRIDDYN',
   ARRAY['037833100','594918104','02079K305','023135106','30303M102',
         '88160R101','67066G104','46625H100','060505104','438516106',
         '17275R102','166764100','931142103','478160104',
         'R144000A1','R144000B2','R144000C3'],
   'PENDING', 'FULL'),

  ('ACATS-TRF-8848',
   'CLI-000143', 'ACC-000848',
   'FIRM-FIDELITY', 'FIRM-GRIDDYN',
   ARRAY['037833100','594918104','67066G104','46625H100',
         '084670702','92826C839','437076102','04010L103'],
   'PENDING', 'FULL');


-- =============================================================
-- Verification (run manually after seed completes)
-- =============================================================

-- Row counts:
--   SELECT 'firm' AS t, COUNT(*) FROM firm
--   UNION ALL SELECT 'client', COUNT(*) FROM client
--   UNION ALL SELECT 'account', COUNT(*) FROM account
--   UNION ALL SELECT 'external_identity', COUNT(*) FROM external_identity
--   UNION ALL SELECT 'transfer', COUNT(*) FROM transfer
--   UNION ALL SELECT 'cusip', COUNT(*) FROM cusip;

-- Validation join (8847 -> OK, 8848 -> MISMATCH):
--   SELECT
--     t._id            AS transfer_id,
--     c.legal_name     AS our_name,
--     ei.external_name AS delivering_firm_name,
--     CASE WHEN c.legal_name = ei.external_name THEN 'OK' ELSE 'MISMATCH' END AS validation
--   FROM transfer t
--   JOIN client c ON c._id = t.internal_client_id
--   JOIN external_identity ei
--     ON ei.internal_client_id = t.internal_client_id
--     AND ei.external_firm_id = t.delivering_firm_id;

-- Transaction log (should show one row per INSERT statement above):
--   SELECT * FROM xt.txs ORDER BY system_time DESC LIMIT 10;
