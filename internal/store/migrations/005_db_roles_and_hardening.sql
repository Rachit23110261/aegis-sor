-- 1. Temporarily drop immutability trigger if re-running migration
DROP TRIGGER IF EXISTS trg_immutable_published_run ON evaluation_runs;

-- 2. Remove any stray future-dated test runs so they cannot violate the check
--    constraint or hijack ORDER BY evaluation_date DESC
DELETE FROM evaluation_runs
WHERE evaluation_date > (NOW() AT TIME ZONE 'UTC')::date;

-- 3. Reject future-dated runs at the database boundary
ALTER TABLE evaluation_runs
    DROP CONSTRAINT IF EXISTS chk_eval_date_not_future;

ALTER TABLE evaluation_runs
    ADD CONSTRAINT chk_eval_date_not_future
    CHECK (evaluation_date <= (NOW() AT TIME ZONE 'UTC')::date);

-- 4. Make PUBLISHED evaluation runs strictly immutable once published
CREATE OR REPLACE FUNCTION prevent_published_run_mutation()
RETURNS TRIGGER AS $$
BEGIN
    IF OLD.state = 'PUBLISHED' THEN
        RAISE EXCEPTION 'evaluation_runs row % is PUBLISHED and cannot be modified or deleted', OLD.run_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_immutable_published_run
    BEFORE UPDATE OR DELETE ON evaluation_runs
    FOR EACH ROW
    EXECUTE FUNCTION prevent_published_run_mutation();

-- 5. Provision least-privilege roles (aegis_web vs aegis_worker)
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'aegis_web') THEN
        CREATE ROLE aegis_web LOGIN PASSWORD 'aegis_web_dev_password';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'aegis_worker') THEN
        CREATE ROLE aegis_worker LOGIN PASSWORD 'aegis_worker_dev_password';
    END IF;
END $$;

GRANT CONNECT ON DATABASE aegis_sor TO aegis_web, aegis_worker;
GRANT USAGE ON SCHEMA public TO aegis_web, aegis_worker;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO aegis_web, aegis_worker;

-- Web API: full CRUD on user/strategy tables, read-only on published runs & leaderboard scores
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO aegis_web;
REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON evaluation_runs, leaderboard_entries, submission_daily_results FROM aegis_web;
REVOKE DELETE, TRUNCATE ON leaderboard_submissions FROM aegis_web;

-- Daily Worker: read-only on user/strategy tables, write access strictly to batch & leaderboard tables
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM aegis_worker;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO aegis_worker;
GRANT UPDATE ON leaderboard_submissions TO aegis_worker;
GRANT INSERT, UPDATE, DELETE ON evaluation_runs, submission_daily_results, leaderboard_entries TO aegis_worker;