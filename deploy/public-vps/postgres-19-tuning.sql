-- Settings CliRelay wants on a small dedicated PostgreSQL instance.
--
-- Applied after the upgrade to 19: the defaults PostgreSQL ships are sized for a
-- general-purpose host, while these nodes run the gateway and the database on the
-- same 2 GB machine. Everything here is online (no table rewrite).
--
--   su - postgres -c "psql" < postgres-19-tuning.sql && systemctl restart postgresql

-- The gateway's working set is the request log and the rollup buckets; 32 MB of
-- shared buffers (the default) cannot hold much of a 4.5 GB table.
ALTER SYSTEM SET shared_buffers = '320MB';
ALTER SYSTEM SET effective_cache_size = '768MB';
ALTER SYSTEM SET work_mem = '8MB';
ALTER SYSTEM SET maintenance_work_mem = '128MB';

-- NVMe storage: the planner's spinning-disk defaults make random I/O look far
-- more expensive than it is, and 19 scales its I/O workers from these numbers.
ALTER SYSTEM SET random_page_cost = 1.1;
ALTER SYSTEM SET effective_io_concurrency = 200;

-- Log tables are written constantly and pruned in large batches. zstd WAL is the
-- best method 19 knows, and lz4 TOAST stores the request/response bodies smaller
-- and decompresses faster than the old pglz default.
ALTER SYSTEM SET wal_compression = on;
ALTER SYSTEM SET default_toast_compression = 'lz4';

-- JIT costs more than it saves on a dataset this size (off by default in 19; pin
-- it so a config change elsewhere cannot turn it back on).
ALTER SYSTEM SET jit = off;

-- Timing data makes pg_stat_io and the slow query log useful.
ALTER SYSTEM SET track_io_timing = on;
ALTER SYSTEM SET log_min_duration_statement = 2000;

-- Three million log rows churn through delete/insert; vacuum needs to keep up and
-- 19 can parallelize it across a table's indexes.
ALTER SYSTEM SET autovacuum_naptime = '30s';
ALTER SYSTEM SET autovacuum_max_workers = 4;
ALTER SYSTEM SET autovacuum_max_parallel_workers = 2;
ALTER SYSTEM SET autovacuum_vacuum_scale_factor = 0.05;
ALTER SYSTEM SET autovacuum_analyze_scale_factor = 0.02;

-- Batch imports (dump restores, merges) write far more than the 1 GB default.
ALTER SYSTEM SET max_wal_size = '2GB';
ALTER SYSTEM SET min_wal_size = '256MB';
ALTER SYSTEM SET checkpoint_timeout = '15min';