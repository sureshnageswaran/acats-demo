# T3
psql -h localhost -p 5432 -d xtdb -U xtdb <<'SQL'
SELECT 'firm' AS t, COUNT(*) FROM firm
UNION ALL SELECT 'client', COUNT(*) FROM client
UNION ALL SELECT 'account', COUNT(*) FROM account
UNION ALL SELECT 'external_identity', COUNT(*) FROM external_identity
UNION ALL SELECT 'transfer', COUNT(*) FROM transfer
UNION ALL SELECT 'cusip', COUNT(*) FROM cusip;
SQL
