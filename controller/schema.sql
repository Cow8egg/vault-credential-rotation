REVOKE ALL ON DATABASE postgres FROM PUBLIC;
CREATE ROLE reader;
GRANT CONNECT ON DATABASE postgres TO reader, operator, issuer;
GRANT reader TO issuer WITH ADMIN OPTION;
CREATE TABLE sample (n int PRIMARY KEY);
INSERT INTO sample VALUES (37);
GRANT SELECT ON sample TO reader;

-- The operator can inspect and retire only generated, already disabled readers.
CREATE FUNCTION retire(target text, emergency boolean) RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE
    affected integer := 0;
BEGIN
    IF target !~ '^ld_[a-z0-9]{16}$' OR NOT EXISTS (
        SELECT FROM pg_roles WHERE rolname = target AND NOT rolcanlogin AND NOT rolsuper
        AND pg_has_role(oid, 'reader', 'member')
    ) THEN
        RAISE EXCEPTION 'ineligible role';
    END IF;
    IF emergency THEN
        SELECT count(*) FILTER (WHERE pg_terminate_backend(pid, 2000)) INTO affected FROM pg_stat_activity
        WHERE usename = target AND datname = 'postgres';
    ELSE
        IF EXISTS (SELECT FROM pg_stat_activity WHERE usename = target) THEN
            RAISE EXCEPTION 'active sessions';
        END IF;
        EXECUTE format('DROP ROLE %I', target);
    END IF;
    RETURN affected;
END;
$$;
REVOKE ALL ON FUNCTION retire(text, boolean) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION retire(text, boolean) TO operator;
ALTER ROLE postgres NOLOGIN;
