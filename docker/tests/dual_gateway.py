"""Exercise the deployed auth_request template with real nginx on loopback."""

import http.client
import json
import shutil
import socket
import subprocess
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

NGINX = Path(__file__).resolve().parents[1] / "nginx"
PREFERENCE = "/console/api/workspaces/current/engine-preference"
KEY = "e8" * 32


def render(root: Path, port: int, go: int, classic: int, key: str):
    options = {
        "NGINX_PORT": f"127.0.0.1:{port}",
        "NGINX_SERVER_NAME": "localhost",
        "DIFY_GO_BACKEND": f"127.0.0.1:{go}",
        "DIFY_CLASSIC_BACKEND": f"127.0.0.1:{classic}",
        "DIFY_ENGINE_ROUTE_KEY": key,
        "ACME_CHALLENGE_LOCATION": "",
        "HTTPS_CONFIG": "",
        "NGINX_PROXY_READ_TIMEOUT": "5s",
        "NGINX_PROXY_SEND_TIMEOUT": "5s",
    }
    for name in ("proxy.conf", "dual.conf"):
        data = (NGINX / (name + ".template")).read_text()
        for param, value in options.items():
            data = data.replace("${" + param + "}", value)
        (root / name).write_text(data)
    shutil.copyfile(NGINX / "dual-proxy.conf", root / "dual-proxy.conf")
    (root / "logs").mkdir(exist_ok=True)
    (root / "nginx.conf").write_text("""
daemon off;
error_log logs/error.log;
pid nginx.pid;
events {}
http {
  access_log off;
  client_body_temp_path body;
  proxy_temp_path proxy;
  map $http_host $dify_request_host { default $http_host; }
  map $http_host $dify_request_port { default $server_port; }
  include dual.conf;
}
""")


class Backend(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if self.path == "/internal/engine-route":
            self.server.decisions.append((self.command, self.headers, body))
            code, engine, delay = self.server.decision
            time.sleep(delay)
            self.send_response(code)
            if engine:
                self.send_header("X-Dify-Engine", engine)
            self.end_headers()
            return
        self.server.writes.append((self.command, self.path, body))
        self.send_response(self.server.status)
        self.send_header("X-Dify-Engine", "upstream")
        self.end_headers()
        data = {"path": self.path, "engine": self.server.engine, "headers": dict(self.headers)}
        self.wfile.write(json.dumps(data).encode())

    do_PUT = do_POST = do_GET


class Gateway(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        def backend(name):
            server = ThreadingHTTPServer(("127.0.0.1", 0), Backend)
            server.engine = name
            server.decisions = []
            server.writes = []
            threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.02}, daemon=True).start()
            cls.addClassCleanup(server.server_close)
            cls.addClassCleanup(server.shutdown)
            return server

        cls.go, cls.classic = backend("go"), backend("python")
        tmp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(tmp.cleanup)
        root = Path(tmp.name)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            cls.port = sock.getsockname()[1]
        render(root, cls.port, cls.go.server_port, cls.classic.server_port, KEY)
        proc = subprocess.Popen(["nginx", "-p", str(root) + "/", "-c", "nginx.conf"])
        cls.addClassCleanup(proc.wait, 5)
        cls.addClassCleanup(proc.terminate)
        for _ in range(100):
            if proc.poll() is not None:
                raise RuntimeError(f"nginx exited with status {proc.returncode}")
            try:
                with socket.create_connection(("127.0.0.1", cls.port), timeout=0.1):
                    return
            except OSError:
                time.sleep(0.02)
        raise TimeoutError("nginx did not listen")

    def setUp(self):
        self.go.decision = 204, "go", 0
        for server in (self.go, self.classic):
            server.status = 200
            server.decisions.clear()
            server.writes.clear()

    def request(self, method, path, expected, status=200):
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=3)
        try:
            conn.request(
                method,
                path,
                b"request-body",
                {
                    "Cookie": "access_token=session",
                    "X-CSRF-Token": "csrf",
                    "Authorization": "Bearer token",
                    "X-App-Code": "site",
                    "X-App-Passport": "passport",
                    "X-Dify-App-ID": "app",
                    "X-Original-URI": "/spoof",
                    "X-Dify-Route-Key": "spoof",
                    "X-Dify-Engine": "go",
                },
            )
            response = conn.getresponse()
            body = response.read()
            self.assertEqual(response.status, status, body[:140])
            if expected is None:
                return
            self.assertEqual(response.getheader("X-Dify-Engine"), expected)
            data = json.loads(body)
            self.assertEqual(data["engine"], expected)
            for header in ("X-Dify-Route-Key", "X-Original-URI", "X-Dify-Engine"):
                self.assertNotIn(header, data["headers"])
            self.assertEqual(data["headers"]["X-CSRF-Token"], "csrf")
            return data["path"]
        finally:
            conn.close()

    # spec: workspace-engine-selection/route-by-the-owner-of-a-request
    def test_protocols_and_private_headers(self):
        for path in (
            "/v1/workflows/run?a=x%2By",
            "/api/site",
            "/console/api/features",
            "/mcp/server/shared/mcp",
            "/openapi/v1/mcp/knowledge",
            "/triggers/plugin/hook",
        ):
            self.assertEqual(self.request("POST", path, "go"), path)
            method, headers, body = self.go.decisions[-1]
            self.assertEqual((method, body), ("GET", b""))
            self.assertEqual(headers["X-Original-URI"], path)
            self.assertEqual(headers["X-Dify-Route-Key"], KEY)
            self.assertEqual(headers["Cookie"], "access_token=session")
            self.assertEqual(headers["Authorization"], "Bearer token")
            self.assertEqual(headers["X-App-Code"], "site")
            self.assertEqual(headers["X-App-Passport"], "passport")
            self.assertEqual(headers["X-Dify-App-ID"], "app")
            self.assertIsNone(headers["X-Dify-Engine"])
            self.assertEqual(self.go.writes[-1], ("POST", path, b"request-body"))
        self.assertFalse(self.classic.writes)

    def test_private_locations_and_fixed_management(self):
        self.go.decision = 204, "python", 0
        for uri in ("/internal/engine-route", "/_engine_route"):
            self.request("GET", uri, None, 404)
        for method in ("GET", "PUT"):
            self.request(method, PREFERENCE, "go")
        self.assertFalse(self.go.decisions)
        self.assertFalse(self.classic.writes)
        self.assertEqual(len(self.go.writes), 2)

    def test_classic_passport_path_preserves_query(self):
        path = "/api/passport/status?app_code=a%2Fb&mode=end_user"
        self.assertEqual(self.request("GET", path, "go"), path)
        self.go.decision = 204, "python", 0
        self.assertEqual(self.request("GET", path, "python"), "/api/login/status?app_code=a%2Fb&mode=end_user")

    # spec: workspace-engine-selection/a-routing-decision-is-unavailable
    def test_unknown_and_failed_decisions_preserve_post(self):
        for decision in (
            (200, "go", 0),
            (204, None, 0),
            (204, "other", 0),
            (401, "go", 0),
            (403, "go", 0),
            (500, "go", 0),
            (204, "go", 0.4),
        ):
            self.go.decision = decision
            self.request("POST", "/v1/workflows/run", "python")
            self.assertEqual(self.classic.writes.pop(), ("POST", "/v1/workflows/run", b"request-body"))
            self.assertFalse(self.go.writes)

    def test_no_replay_after_business_failure(self):
        for status in (401, 403, 500, 503):
            self.go.status = status
            self.request("POST", "/v1/workflows/run", "go", status)
        self.assertFalse(self.classic.writes)
        self.assertEqual(len(self.go.writes), 4)


if __name__ == "__main__":
    unittest.main()
