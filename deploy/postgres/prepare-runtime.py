"""Prepare runtime DB logins without exposing credentials to a terminal or CI."""
import argparse
import fcntl
import json
import os
import secrets
from pathlib import Path
import stat
import subprocess
import tempfile
from urllib.parse import urlsplit

ROLES = {
    "stroy_api": "API_DATABASE_URL",
    "stroy_access_bot": "ACCESS_BOT_DATABASE_URL",
    "stroy_watchdog": "WATCHDOG_DATABASE_URL",
}


def provision(apply):
    path = Path(".env")
    info = path.lstat()
    if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.geteuid()
            or info.st_mode & 0o077):
        raise SystemExit("Expected a private deployment .env owned by this user")
    with path.open("rb") as current:
        fcntl.flock(current, fcntl.LOCK_EX | fcntl.LOCK_NB)
        original = current.read()
        if any(key.encode() + b"=" in original for key in ROLES.values()):
            raise SystemExit("Existing runtime configuration, refusing to overwrite")
        env = json.loads(subprocess.check_output(
            ["docker", "inspect", "--format", "{{json .Config.Env}}", "stroy-api"]))
        url = urlsplit(next(v.partition("=")[2] for v in env if v.startswith("DATABASE_URL=")))
        if (url.scheme not in ("postgres", "postgresql") or url.path != "/stroy"
                or url.hostname not in ("postgres", "stroy-postgres")
                or "sslmode=verify-full" not in url.query.split("&")
                or "'" in url.query or "\n" in url.query):
            raise SystemExit("Unexpected database or TLS settings")
        grants = Path(__file__).with_name("runtime-grants.sql").read_text()
        if grants.count("BEGIN;") != 1 or not grants.rstrip().endswith("COMMIT;"):
            raise SystemExit("Expected a transactional grants file")
        # Generate passwords inside PostgreSQL. Never pass cleartext credentials
        # on the command line, in SQL submitted by the client, or to logs.
        setup = """
        SET LOCAL password_encryption='scram-sha-256';
        CREATE TEMP TABLE new_logins(login text, secret text) ON COMMIT DROP;
        DO $create$
        DECLARE r text; p text;
        BEGIN
          IF current_database() <> 'stroy' THEN RAISE EXCEPTION 'unexpected database'; END IF;
          FOREACH r IN ARRAY ARRAY['stroy_api','stroy_access_bot','stroy_watchdog'] LOOP
            p := encode(gen_random_bytes(32),'hex');
            EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD %L',r,p);
            INSERT INTO new_logins VALUES(r,p);
          END LOOP;
        END $create$;
        """
        sql = grants.replace("BEGIN;", "BEGIN;\n" + setup).replace(
            "COMMIT;", "SELECT login,secret FROM new_logins;\n" + ("COMMIT;" if apply else "ROLLBACK;"))
        result = subprocess.run(
            ["docker", "exec", "-i", "stroy-postgres", "sh", "-ec",
             'exec psql -qAtX -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"'],
            input=sql, text=True, capture_output=True, timeout=25)
        if result.returncode:
            raise SystemExit("Role transaction failed. Check schema, role names and database permissions.")
        passwords = dict(row.split("|", 1) for row in result.stdout.splitlines())
        if passwords.keys() != ROLES.keys():
            raise SystemExit("Unexpected role result")
        if not apply:
            print("Role grants verified and rolled back")
            return
        additions = []
        if b"WATCHDOG_REPORT_TOKEN=" not in original:
            additions.append(f"WATCHDOG_REPORT_TOKEN='{secrets.token_hex(32)}'\n")
        for role, key in ROLES.items():
            endpoint = url.netloc.rsplit("@", 1)[-1]
            value = url._replace(netloc=f"{role}:{passwords[role]}@{endpoint}").geturl()
            additions.append(f"{key}='{value}'\n")
        with tempfile.NamedTemporaryFile(dir=".",prefix=".env.roles.",delete=False) as tmp:
            tmp.write(original + b"\n" + "".join(additions).encode())
            tmp.flush()
            os.fsync(tmp.fileno())
        if path.lstat().st_ino != info.st_ino or path.read_bytes() != original:
            raise SystemExit("Deployment settings changed concurrently. Reconcile private .env.roles file.")
        os.replace(tmp.name, path)
        print("Three scoped logins prepared. Running services unchanged.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apply", action="store_true")
    provision(parser.parse_args().apply)
