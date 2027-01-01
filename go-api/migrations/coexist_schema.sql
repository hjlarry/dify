-- Pin a reviewed, manually provisioned Python schema. Keep the Go migration
-- ledger and its objects out of the input so applying coexist is idempotent.
WITH columns AS (
    SELECT c.relname AS tbl, a.attname AS col, format_type(a.atttypid, a.atttypmod) AS typ,
           a.attnotnull, a.attidentity, a.attgenerated, pg_get_expr(d.adbin, d.adrelid) AS def
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    JOIN pg_attribute a ON a.attrelid = c.oid
    LEFT JOIN pg_attrdef d ON d.adrelid = c.oid AND d.adnum = a.attnum
    WHERE n.nspname = 'public' AND c.relkind IN ('r','p') AND left(c.relname, 3) <> 'go_'
      AND a.attnum > 0 AND NOT a.attisdropped
), indexes AS (
    SELECT tablename, indexname, indexdef FROM pg_indexes
    WHERE schemaname = 'public' AND left(tablename, 3) <> 'go_' AND left(indexname, 3) <> 'go_'
)
SELECT encode(sha256(convert_to(jsonb_build_array(
    min(version_num),
    (SELECT jsonb_agg(c ORDER BY tbl COLLATE "C", col COLLATE "C") FROM columns c),
    (SELECT jsonb_agg(i ORDER BY indexname COLLATE "C") FROM indexes i)
)::text, 'UTF8')), 'hex')
FROM public.alembic_version
HAVING count(*) = 1 AND min(version_num) <> '';
