"""Run from api/ with uv run --no-sync python -B ../go-api/internal/identity/testdata/check_sessions.py.

Requires local PostgreSQL and Redis server binaries on PATH. Uses only disposable
storage and private sockets. Loads the reference services for compatibility tests.
"""

import base64
import concurrent.futures as cf
import contextlib
import os
import secrets
import shutil
import socket
import subprocess as sp
import sys
import tempfile
import time
from pathlib import Path
from types import SimpleNamespace


def main():
    root = Path(__file__).resolve().parents[4] / "api"
    go = root.parent / "go-api"
    pg_bin = shutil.which("postgres")
    if not pg_bin:
        raise RuntimeError("Put PostgreSQL server binaries on PATH")
    pg = Path(pg_bin).parent
    rb = shutil.which("redis-server")
    if not rb:
        raise RuntimeError("Put redis-server on PATH")
    cfg = {
        "DEPLOYMENT_EDITION": "COMMUNITY",
        "SECRET_KEY": secrets.token_urlsafe(32),
        "PASSWORD_PEPPER": "isolated-smoke",
        "REDIS_KEY_PREFIX": "",
        "APP_WEB_URL": "http://localhost/share/",
        "CONSOLE_WEB_URL": "",
        "CONSOLE_API_URL": "",
        "KNOWLEDGE_FS_ENABLED": "false",
        "ENABLE_SKILL": "true",
        "ENABLE_COLLABORATION_MODE": "true",
        "WORKFLOW_POINT_AND_TALK_ENABLED": "true",
        "ENABLE_EVALUATION": "false",
        "CONSOLE_END_USER_AUTH_ENABLED": "false",
        "WEBAPP_ACCOUNT_PASSPORT_ENABLED": "false",
        "ENABLE_EMAIL_PASSWORD_LOGIN": "true",
        "RBAC_ENABLED": "false",
    }
    for name in ("PGHOSTADDR", "PGSERVICE", "PGOPTIONS"):
        os.environ.pop(name, None)
    os.environ.update(cfg)
    sys.path.insert(0, str(root))
    import httpx
    import psycopg
    import redis
    from Crypto.PublicKey import RSA

    from extensions.application_services.system import build_feature_queries
    from libs import gmpy2_pkcs10aep_cipher
    from libs.passport import PassportService
    from libs.password import compare_password
    from libs.rsa import decrypt_token_with_decoding, encrypt
    from services.account.login_adapters import RedisAccountSessionGateway
    from services.feature_service_gateway import FeatureServiceGateway
    from services.rbac.builtin import builtin_permissions

    def exec_pg(*args):
        sp.run([pg / args[0], *args[1:]], check=True, stdout=sp.DEVNULL)

    def stop(p):
        p.terminate()
        try:
            p.wait(6)
        except sp.TimeoutExpired:
            p.kill()
            p.wait()

    with tempfile.TemporaryDirectory(dir="/tmp", prefix="s01-") as folder, contextlib.ExitStack() as clean:
        base = Path(folder)
        sp.run(["go", "build", "-o", base / "go-api", "./cmd/api"], check=True, cwd=go)
        data = base / "pg"
        exec_pg(
            "initdb",
            "-D",
            data,
            "-U",
            "postgres",
            "--no-locale",
            "-E",
            "UTF8",
            "--auth-local=trust",
            "--auth-host=reject",
            "--no-sync",
        )
        exec_pg("pg_ctl", "-D", data, "-l", base / "log", "-o", f"-F -h '' -k {folder} -p 5432", "-w", "start")
        clean.callback(exec_pg, "pg_ctl", "-D", data, "-m", "immediate", "-w", "stop")
        db = clean.enter_context(
            psycopg.connect(host=folder, user="postgres", dbname="postgres", port=5432, autocommit=True)
        )
        if Path(db.execute("SHOW data_directory").fetchone()[0]).resolve() != data.resolve():
            raise RuntimeError("Refusing to load schema outside private cluster")
        schema = (root.parent / "go-api/spec/schema.sql").read_text()
        m = next((root / "migrations/versions").glob("*-1c9ba48be8e4_*.py")).read_text()
        if db.info.server_version < 180000:
            db.execute(m[m.index("DO $do$") : m.index("$do$;") + 5])
        db.execute(
            schema.replace(
                'CREATE EXTENSION IF NOT EXISTS "uuid-ossp";',
                "CREATE FUNCTION uuid_generate_v4() RETURNS uuid LANGUAGE SQL VOLATILE AS 'SELECT gen_random_uuid()';",
            )
        )
        db.execute((root.parent / "go-api/internal/repo/sqlc/legacy.sql").read_text())
        sock = base / "redis.sock"
        redis_process = sp.Popen(
            [
                rb,
                "--bind",
                "127.0.0.1",
                "--port",
                "0",
                "--unixsocket",
                sock,
                "--dir",
                base,
                "--save",
                "",
                "--appendonly",
                "no",
            ],
            stdout=sp.DEVNULL,
        )
        clean.callback(stop, redis_process)
        redis_url = f"unix://{sock}?db=0"
        cache = redis.Redis.from_url(redis_url)
        for _ in range(100):
            if sock.exists() and cache.ping():
                break
            time.sleep(0.025)
        assert cache.ping()
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            addr = f"127.0.0.1:{listener.getsockname()[1]}"
        env = {
            **cfg,
            "GO_API_ADDR": addr,
            "DATABASE_URL": "postgres://postgres@/postgres?host=" + folder + "&sslmode=disable",
            "REDIS_URL": redis_url,
            "STORAGE_LOCAL_PATH": str(base / "storage"),
        }
        server = sp.Popen([base / "go-api"], env=env, cwd=base)
        clean.callback(stop, server)
        url = f"http://{addr}/console/api/"
        client = clean.enter_context(httpx.Client(base_url=url, trust_env=False))
        for _ in range(100):
            assert server.poll() is None
            try:
                if client.get("setup").json()["step"] == "not_started":
                    break
            except httpx.ConnectError:
                time.sleep(0.025)
        plain = "Local-12345678"
        res = client.post(
            "setup", json={"name": "Alice", "email": "alice@example.org", "password": plain, "language": "zh-Hans"}
        )
        assert res.status_code == 201, (res.status_code, res.text)
        aid, tnt, digest, salt, public, instance, ref = db.execute(
            "SELECT a.id,t.id,password,password_salt,encrypt_public_key,instance_id,"
            "deployment_credential_key_ref FROM accounts a CROSS JOIN tenants t CROSS JOIN dify_setups"
        ).fetchone()
        assert compare_password(plain, digest, salt)
        for keyname, reference in [(str(tnt), public), ("deployments/" + instance, ref)]:
            key = RSA.import_key((base / "storage/privkeys" / keyname / "private.pem").read_bytes())
            assert key.publickey().export_key().decode() == reference
            enc = encrypt("interop", reference)
            assert decrypt_token_with_decoding(enc, key, gmpy2_pkcs10aep_cipher.new(key)) == "interop"
        sys.stdout.write("OK 1.21.1 password + RSA workspace/deployment keys\n")
        res = client.post(
            "login", json={"email": "alice@example.org", "password": base64.b64encode(plain.encode()).decode()}
        )
        assert res.json() == {"result": "success", "data": None}, (res.status_code, res.text)
        jar = client.cookies
        python = RedisAccountSessionGateway(redis=cache)
        assert python.resolve_refresh_token(jar["refresh_token"]) == str(aid)
        assert PassportService().verify(jar["access_token"])["user_id"] == str(aid)
        assert PassportService().verify(jar["csrf_token"])["sub"] == str(aid)
        headers = {"X-CSRF-Token": jar["csrf_token"]}
        paths = [
            "account/profile",
            "workspaces",
            "workspaces/current/summary",
            "workspaces/current/rbac/my-permissions",
            "features",
        ]
        with cf.ThreadPoolExecutor(max_workers=5) as pool:
            results = list(pool.map(lambda path: client.get(path, headers=headers), paths))
        for path, resp in zip(paths, results, strict=True):
            assert resp.status_code == 200, (path, resp.status_code, resp.text)
        assert results[0].json()["id"] == str(aid)
        assert results[1].json()["workspaces"][0]["id"] == str(tnt)
        assert results[2].json() == {
            "id": str(tnt),
            "name": "Alice's Workspace",
            "role": "owner",
            "plan": None,
            "credits": None,
        }
        assert results[3].json() == builtin_permissions("owner").model_dump(mode="json")
        features = (
            build_feature_queries(FeatureServiceGateway())
            .get_console_features(SimpleNamespace(active_workspace_id=str(tnt)))
            .model_dump(mode="json")
        )
        snapshot = results[4].json()
        assert snapshot == features, {
            k: (snapshot.get(k), features.get(k))
            for k in set(snapshot) | set(features)
            if snapshot.get(k) != features.get(k)
        }
        sys.stdout.write("OK 1.21.1 reads Go session + 5 concurrent Console responses\n")
        for role in ["admin", "editor", "normal", "dataset_operator", "owner"]:
            db.execute("update tenant_account_joins set role=%s where account_id=%s and tenant_id=%s", (role, aid, tnt))
            assert client.get(paths[3], headers=headers).json() == builtin_permissions(role).model_dump(mode="json"), (
                role
            )
        old = python.issue(str(aid))
        client.cookies.clear()
        client.cookies.update(
            {"access_token": old.access_token, "csrf_token": old.csrf_token, "refresh_token": old.refresh_token}
        )
        assert client.get("account/profile", headers={"X-CSRF-Token": old.csrf_token}).status_code == 200

        def refresh(_):
            with httpx.Client(base_url=url, trust_env=False, cookies={"refresh_token": old.refresh_token}) as c:
                return c.post("refresh-token", json={}).status_code

        with cf.ThreadPoolExecutor(max_workers=8) as pool:
            results = list(pool.map(refresh, range(8)))
        assert results.count(200) == 1, results
        assert results.count(401) == 7, results
        assert python.resolve_refresh_token(old.refresh_token) is None
        sys.stdout.write(
            "OK 5 Python role snapshots + Go reads Python session + 8 concurrent refreshes on real Redis\n"
        )


if __name__ == "__main__":
    main()
