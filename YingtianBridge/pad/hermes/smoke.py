#!/usr/bin/env python3
"""Read-only transport test. Restrict requests to a single synthetic Mac lab."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import runpy
import sys

PROBE = "YTB_PROBE_V1\n"
MCP_TOOLS = set("""
project_list project_info project_tree project_read project_search project_git_status project_diff
capability_list capability_query capability_propose agent_list agent_analyze agent_continue
proposal_create proposal_revise review_discuss review_request task_list task_status task_cancel
""".split())


def require(ok):
    if not ok:
        raise ValueError("unexpected result")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--pair", required=True, type=Path)
    parser.add_argument("--project", required=True)
    args = parser.parse_args()
    stage = "pair"
    try:
        require(re.fullmatch(r"[a-zA-Z0-9_-]{1,64}", args.project))
        api = runpy.run_path(str(Path(__file__).resolve().with_name("bridge_stdio.py")))
        pair = api["pinned_pair"](args.pair)
        counter = 0

        def request(method, params=None):
            nonlocal counter
            counter += 1
            msg = {"jsonrpc": "2.0", "method": method, "params": params or {}}
            if not method.startswith("notifications/"):
                msg["id"] = counter
            res = api["relay"](pair, msg)
            if "id" not in msg:
                require(res is None)
                return
            require(res["jsonrpc"] == "2.0" and "error" not in res)
            return res["result"]

        def read(tool, arguments, refused=False):
            require(tool in {"project_list", "project_read", "capability_list", "agent_list"})
            res = request("tools/call", {"name": tool, "arguments": arguments})
            require(res["isError"] is refused and len(res["content"]) == 1)
            require(res["content"][0]["type"] == "text")
            if not refused:
                return json.loads(res["content"][0]["text"])
            require(res["content"][0]["text"] in (
                "目标未授权、文件类型不支持或超出范围", "请切换到「项目文件」模式后重试"))

        stage = "handshake"
        hello = request("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                                       "clientInfo": {"name": "ytb-probe", "version": "1"}})
        require(hello["serverInfo"]["name"] == "yingtian-bridge")
        stage = "mac_version"
        require(hello["serverInfo"]["version"] == "1.1.0-dev")
        require(hello["protocolVersion"] == "2025-06-18")
        request("notifications/initialized")
        stage = "tools"
        names = [item["name"] for item in request("tools/list")["tools"]]
        require(len(names) == len(MCP_TOOLS) and set(names) == MCP_TOOLS)
        stage = "lab_scope"
        projects = read("project_list", {})
        require(len(projects) == 1)
        p = projects[0]
        require(p["id"] == args.project and p["name"] == "YTB-Lab")
        require(p["directories"] == ["public"] and p["agent"] is False and p["canPropose"] is False)
        require(read("agent_list", {"project": args.project}) == [])
        require(read("capability_list", {"project": args.project}) == [])
        stage = "read_probe"
        data = {"project": args.project, "path": "public/probe.txt", "mode": "A"}
        file = read("project_read", data)
        require(file["text"] == PROBE and file["path"] == data["path"])
        require(file["sha256"] == hashlib.sha256(PROBE.encode()).hexdigest())
        stage = "directory_denial"
        read("project_read", dict(data, path="denied/probe.txt"), True)
        stage = "mode_denial"
        read("project_read", dict(data, mode="B"), True)
        print("PASS ytb-probe-v1 handshake tools lab_scope read_probe directory_denial mode_denial")
        return 0
    except Exception:
        # Deliberately withhold file contents, URLs, local paths and credential values.
        print("FAIL ytb-probe-v1 " + stage, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
