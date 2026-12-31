"""Offline stdio checks. Replace both pairing and HTTPS before running main."""
import errno
import http.client
import io
import json
from pathlib import Path
import runpy
import socket
import ssl
import sys
import unittest
from unittest.mock import Mock, patch


SCRIPT = Path(__file__).resolve().parents[1] / "pad/hermes/bridge_stdio.py"
PRIVATE = "private-detail https://fixture.invalid/mcp\nBEGIN CERTIFICATE\nPRIVATE KEY"
MESSAGES = {
    "wg_offline": "请先在系统 WireGuard 开启配对中转隧道",
    "mac_unreachable": "请检查 Mac 端玄戒连接器是否已点「开启远程访问」且中转握手正常",
    "tls_failed": "请核对配对证书是否已重新签发或过期，必要时重新导入 pad.json",
    "policy_denied": "请核对 Mac 端该项目是否已启用、文件/工具范围及当前模式",
    "scm_expired": "请在 Mac 端「刷新授权」后重试（仅只读刷新无需断开隧道）",
    "downstream_timeout": "请求可能已在 Mac/下游执行，禁止自动重发，请先查询任务状态",
    "": "连接器未返回有效结果，请先核实任务状态，禁止自动重发。",
}


class StdioTests(unittest.TestCase):
    def exchange(self, *requests, local=False):
        main = runpy.run_path(str(SCRIPT))["main"]
        body = "".join(json.dumps(dict(jsonrpc="2.0", **r)) + "\n" for r in requests)
        stdin = io.TextIOWrapper(io.BytesIO(body.encode()))
        stdout, stderr = io.StringIO(), io.StringIO()
        pair = ("fixture.invalid", 8443, object())
        argv = [str(SCRIPT)] + (["--local-catalog"] if local else [])
        with patch.dict(main.__globals__, pinned_pair=lambda _: pair), \
                patch.multiple(sys, argv=argv, stdin=stdin, stdout=stdout, stderr=stderr):
            self.assertEqual(main(), 0)
        self.assertEqual(stderr.getvalue(), "")
        for marker in ("private-detail", "fixture.invalid", "BEGIN CERTIFICATE", "PRIVATE KEY", "Traceback"):
            self.assertNotIn(marker, stdout.getvalue())
        return [json.loads(line) for line in stdout.getvalue().splitlines()]

    def assert_diagnostic(self, code):
        reply, = self.exchange({"method": "tools/call", "id": 7})
        self.assertEqual(reply, {"jsonrpc": "2.0", "id": 7, "error": {
            "code": -32002, "data": {"code": code}, "message": MESSAGES[code]}})

    @patch("http.client.HTTPSConnection")
    def test_probes_and_admin_stay_local(self, https):
        replies = self.exchange({"method": "server/discover", "id": 0},
                                {"method": "server/discover"}, {"method": "approve", "id": "blocked"})
        https.assert_not_called()
        self.assertEqual([(r["id"], r["error"]["code"]) for r in replies],
                         [(0, -32601), ("blocked", -32002)])
        self.assertIs(type(replies[0]["id"]), int)

    @patch("http.client.HTTPSConnection")
    def test_local_catalog_is_explicitly_offline(self, https):
        versions = ("2025-03-26", "2025-06-18", "2025-11-25", "other")
        for version in versions:
            with self.subTest(version=version):
                hello, ping, catalog, probe = self.exchange(
                    {"method": "initialize", "params": {"protocolVersion": version}, "id": 0},
                    {"method": "notifications/initialized"}, {"method": "ping", "id": 1},
                    {"method": "tools/list", "id": 2}, {"method": "server/discover", "id": 3},
                    {"method": "server/discover"}, local=True)
                result = hello["result"]
                self.assertEqual(hello["id"], 0)
                self.assertEqual(result["serverInfo"]["version"], "local-catalog-v1")
                self.assertEqual(result["protocolVersion"], "2025-11-25" if version == "other" else version)
                self.assertIn("离线目录", result["instructions"])
                self.assertIn("未验证 Mac 在线状态和项目权限", result["instructions"])
                self.assertEqual(ping["result"], {})
                expected = json.loads(SCRIPT.with_name("tool_catalog.json").read_bytes())
                self.assertEqual(catalog["result"], {"tools": expected})
                self.assertEqual(probe["error"]["code"], -32601)
        https.assert_not_called()

    @patch("http.client.HTTPSConnection")
    def test_local_catalog_requires_intact_file(self, https):
        main = runpy.run_path(str(SCRIPT))["main"]
        stdout, stderr = io.StringIO(), io.StringIO()
        with patch.dict(main.__globals__, pinned_pair=lambda _: object()), \
                patch.multiple(sys, argv=[str(SCRIPT), "--local-catalog"], stdout=stdout, stderr=stderr), \
                patch.object(Path, "read_bytes", return_value=b'[{"name":"approve"}]'):
            self.assertEqual(main(), 2)
        self.assertEqual(stdout.getvalue(), "")
        self.assertIn("目录", stderr.getvalue())
        https.assert_not_called()

    @patch("http.client.HTTPSConnection")
    def test_local_catalog_reconnects_only_for_new_calls(self, https):
        # One stdio process survives an outage. A failed call is never
        # replayed and a previous successful result cannot mask an outage.
        conn = https.return_value
        conn.request.side_effect = [None, TimeoutError("private-detail"), None]
        res = conn.getresponse.return_value
        res.status = 200
        res.read.side_effect = [b'{"id":1,"result":"first"}', b'{"id":3,"result":"restored"}']
        call = {"method": "tools/call", "params": {"name": "project_list", "arguments": {}}}
        first, failed, ping, restored = self.exchange(
            dict(call, id=1), dict(call, id=2), {"method": "ping", "id": "ping"},
            dict(call, id=3), local=True)
        self.assertEqual(first["result"], "first")
        self.assertEqual(failed["error"]["code"], -32002)
        self.assertEqual(ping["result"], {})
        self.assertEqual(restored["result"], "restored")
        self.assertEqual(https.call_count, 3)
        self.assertEqual(conn.close.call_count, 3)
        self.assertEqual([json.loads(c.kwargs["body"])["id"] for c in conn.request.call_args_list], [1, 2, 3])

    def test_timeouts_close_once_without_replay(self):
        for phase in ("connect", "headers", "read"):
            with self.subTest(phase=phase), patch("http.client.HTTPSConnection") as https:
                conn = https.return_value
                res = conn.getresponse.return_value
                res.status = 200
                failure = {"connect": conn.request, "headers": conn.getresponse, "read": res.read}[phase]
                failure.side_effect = TimeoutError(PRIVATE) if phase == "connect" else socket.timeout(PRIVATE)
                self.assert_diagnostic("mac_unreachable" if phase == "connect" else "downstream_timeout")
                https.assert_called_once()
                self.assertEqual(https.call_args.kwargs["timeout"], 15)
                conn.request.assert_called_once()
                conn.close.assert_called_once_with()
                if phase == "connect":
                    conn.getresponse.assert_not_called()
                else:
                    conn.sock.settimeout.assert_called_once_with(125)
                    conn.getresponse.assert_called_once_with()
                    self.assertEqual(res.read.call_count, int(phase == "read"))

    @patch("socket.create_connection")
    def test_real_https_client_switches_timeout_before_getresponse(self, dial):
        # Exercise the same hooks as loopbackStdio without opening a listener.
        relay = runpy.run_path(str(SCRIPT))["relay"]
        context = Mock(spec=ssl.SSLContext)
        receive = http.client.HTTPSConnection.getresponse

        def check_timeout(conn):
            self.assertEqual(conn.sock.gettimeout(), 125)
            return receive(conn)

        client, peer = socket.socketpair()
        with client, peer, patch.object(http.client.HTTPSConnection, "getresponse", check_timeout):
            context.wrap_socket.return_value = client
            peer.sendall(b'HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n{"id":7,"result":{}}')
            peer.shutdown(socket.SHUT_WR)
            reply = relay(("fixture.invalid", 8443, context), {"jsonrpc": "2.0", "id": 7, "method": "ping"})
        self.assertEqual(reply["result"], {})
        dial.assert_called_once()
        address, *args = dial.call_args.args
        self.assertEqual(address, ("fixture.invalid", 8443))
        self.assertEqual(args[0] if args else dial.call_args.kwargs["timeout"], 15)

    def test_network_and_tls_failures(self):
        for exc, code in (
            (OSError(errno.ENETUNREACH, PRIVATE), "wg_offline"),
            (OSError(errno.ECONNREFUSED, PRIVATE), "mac_unreachable"),
            (OSError(errno.EHOSTUNREACH, PRIVATE), "mac_unreachable"),
            (ssl.SSLError(PRIVATE), "tls_failed"),
            (ssl.SSLCertVerificationError(PRIVATE), "tls_failed"),
            (OSError(PRIVATE), ""),
            (ValueError(PRIVATE), ""),
        ):
            with self.subTest(code=code), patch("http.client.HTTPSConnection") as https:
                conn = https.return_value
                conn.request.side_effect = exc
                self.assert_diagnostic(code)
                conn.request.assert_called_once()
                conn.close.assert_called_once_with()

    def test_http_refusals_never_read_body(self):
        for status, code in ((401, "scm_expired"), (403, "policy_denied"), (429, "policy_denied"), (500, "")):
            with self.subTest(status=status), patch("http.client.HTTPSConnection") as https:
                res = https.return_value.getresponse.return_value
                res.status = status
                res.reason = PRIVATE
                self.assert_diagnostic(code)
                res.read.assert_not_called()

    @patch("http.client.HTTPSConnection")
    def test_server_errors_never_forward_private_fields(self, https):
        res = https.return_value.getresponse.return_value
        res.status = 200
        for text, code in (("SCM 未授权", "scm_expired"), ("scm 凭证已失效", "scm_expired"),
                           ("SCM token expired", "scm_expired"), ("项目未获授权", "policy_denied"),
                           ("工具未授权", "policy_denied"), ("请切换模式", "policy_denied"),
                           ("请切换到「MCP 工具」模式后重试", "policy_denied"),
                           ("请切换到「独立分析」模式后重试", "policy_denied"),
                           ("项目未启用", "policy_denied"), ("模式拒绝", "policy_denied"),
                           ("项目读取异常", "")):
            with self.subTest(text=text):
                res.read.return_value = json.dumps({"id": 7, "error": {
                    "message": text + PRIVATE, "data": PRIVATE, "code": -32000}}).encode()
                self.assert_diagnostic(code)
                res.read.return_value = json.dumps({"id": 7, "result": {
                    "isError": True, "content": [{"text": text + PRIVATE}], "_meta": PRIVATE}}).encode()
                reply, = self.exchange({"method": "tools/call", "id": 7})
                self.assertEqual(reply, {"jsonrpc": "2.0", "id": 7, "result": {
                    "isError": True, "content": [{"type": "text", "text": MESSAGES[code]}],
                    "_meta": {"errorCode": code}}})

    @patch("http.client.HTTPSConnection")
    def test_malformed_tool_error_keeps_safe_mcp_result(self, https):
        res = https.return_value.getresponse.return_value
        res.status = 200
        for content in ([], None, PRIVATE, {"text": PRIVATE}, [None], [{}],
                        [{"text": [PRIVATE]}], [PRIVATE, {"text": "项目未启用"}]):
            with self.subTest(content=content):
                res.read.return_value = json.dumps({"id": 7, "result": {
                    "isError": True, "content": content, "_meta": PRIVATE}}).encode()
                reply, = self.exchange({"method": "tools/call", "id": 7})
                self.assertEqual(reply, {"jsonrpc": "2.0", "id": 7, "result": {
                    "isError": True, "content": [{"type": "text", "text": MESSAGES[""]}],
                    "_meta": {"errorCode": ""}}})

    @patch("http.client.HTTPSConnection")
    def test_mcp_probe_and_protocol_error_compatibility(self, https):
        res = https.return_value.getresponse.return_value
        res.status = 200
        for text in ("目标未授权、文件类型不支持或超出范围", "请切换到「项目文件」模式后重试",
                     "请切换到「MCP 工具」模式后重试", "请切换到「独立分析」模式后重试",
                     "MCP 工具或参数范围未获独立授权", "状态、版本或授权已变化，操作未执行"):
            res.read.return_value = json.dumps({"id": 0, "result": {
                "isError": True, "content": [{"type": "text", "text": text}]}}).encode()
            reply, = self.exchange({"method": "tools/call", "id": 0})
            self.assertNotIn("error", reply)
            self.assertTrue(reply["result"]["isError"])
            self.assertEqual(reply["result"]["content"], [{"type": "text", "text": text}])
            self.assertEqual(reply["result"]["_meta"]["errorCode"], "policy_denied")
        res.read.return_value = json.dumps({"id": 0, "error": {"code": -32602, "message": PRIVATE}}).encode()
        reply, = self.exchange({"method": "tools/call", "id": 0})
        self.assertEqual(reply["error"]["code"], -32602)

    @patch("http.client.HTTPSConnection")
    def test_read_tls_failure_and_failed_notification(self, https):
        conn = https.return_value
        conn.getresponse.side_effect = ssl.SSLError(PRIVATE)
        self.assert_diagnostic("tls_failed")
        self.assertEqual(self.exchange({"method": "notifications/cancelled"}), [])
        self.assertEqual(conn.request.call_count, 2)
        self.assertEqual(conn.close.call_count, 2)


if __name__ == "__main__":
    unittest.main()
