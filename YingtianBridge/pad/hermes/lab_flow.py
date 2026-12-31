"""Staged YTB-Lab acceptance. No approval, automatic mutation retries or raw response output."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import runpy
import sys
import time

PROBE = "YTB_PROBE_V1\n"
BEFORE = "YTB_BEFORE_V1\n"
AFTER = "YTB_AFTER_V1\n"
RULES = "联调专用。仅在本人确认后允许把 public/change.txt 中唯一一行 YTB_BEFORE_V1 改为 YTB_AFTER_V1，保留行尾换行。其他写入一律拒绝。\n"
STATE_DENIAL = "状态、版本或授权已变化，操作未执行"
TOOL_DENIAL = "MCP 工具或参数范围未获独立授权"
CHANGE = "public/change.txt"
STAGES = ("tools", "analysis", "rehearse", "propose", "receipt")
ALLOWED = {"project_list", "project_read", "capability_list", "capability_query", "agent_analyze",
           "agent_continue", "proposal_create", "review_discuss", "proposal_revise",
           "task_list", "task_status", "task_cancel"}


def require(value):
    if not value:
        raise ValueError("unexpected response")


def sha(text):
    return hashlib.sha256(text.encode()).hexdigest()


class Lab:
    def __init__(self, options):
        self.options = options
        self.project = options.project
        self.counter = 0
        self.step = "pair"
        api = runpy.run_path(str(Path(__file__).resolve().with_name("bridge_stdio.py")))
        self.pair = api["pinned_pair"](options.pair)
        self.relay = api["relay"]

    def request(self, method, params):
        self.counter += 1
        result = self.relay(self.pair, {"jsonrpc": "2.0", "method": method, "params": params, "id": self.counter})
        require(result["id"] == self.counter and result["jsonrpc"] == "2.0" and "error" not in result)
        return result["result"]

    def call(self, name, expected_error=None, **args):
        require(name in ALLOWED)
        self.step = name
        if name != "project_list":
            args["project"] = self.project
        res = self.request("tools/call", {"name": name, "arguments": args})
        require(len(res["content"]) == 1 and res["content"][0]["type"] == "text")
        text = res["content"][0]["text"]
        if expected_error:
            require(res["isError"] is True and text == expected_error)
            return
        require(res["isError"] is False)
        return json.loads(text)

    def read(self, path, text, mode="A"):
        data = self.call("project_read", mode=mode, path=path)
        require(data["path"] == path and data["text"] == text and data["sha256"] == sha(text))

    def scope(self):
        self.step = "version"
        result = self.request("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                              "clientInfo": {"name": "ytb-lab", "version": "1"}})
        require(result["serverInfo"] == {"name": "yingtian-bridge", "version": "1.1.0-dev"})
        require(self.relay(self.pair, {"jsonrpc": "2.0", "method": "notifications/initialized"}) is None)
        stage = self.options.stage
        ps = self.call("project_list")
        require(len(ps) == 1 and ps[0]["name"] == "YTB-Lab" and ps[0]["id"] == self.project)
        require(ps[0]["directories"] == ["public"] and ps[0]["defaultMode"] == "auto")
        require(ps[0]["agent"] is (stage != "tools"))
        require(ps[0]["canPropose"] is (stage in ("rehearse", "propose", "receipt")))
        self.read("public/probe.txt", PROBE)
        self.read("public/rules.md", RULES)
        self.read(CHANGE, AFTER if stage == "receipt" else BEFORE)
        caps = self.call("capability_list")
        require(len(caps) == 1)
        cap = caps[0]
        require(cap["tool"] == "snapshot_search" and cap["mode"] == "read" and
                sorted(cap["params"]) == ["limit", "query"] and
                re.fullmatch("role-snapshot-[a-f0-9]{6,8}", cap["service"]))
        self.service = cap["service"]

    def tools(self):
        query = {"query": "YTB_LAB_QUERY", "limit": 1}

        def positive():
            data = self.call("capability_query", mode="B", service=self.service, tool="snapshot_search",
                             arguments=query)["structuredContent"]
            require(data["role"] == "lab_quality" and data["sourceType"] == "offline_snapshot")
            require(len(data["results"]) == 1 and data["results"][0]["id"] == "LAB-01" and
                    data["results"][0]["snippet"] == "YTB_LAB_MATCH_V1")

        positive()
        self.call("capability_query", TOOL_DENIAL, mode="B", service=self.service, tool="snapshot_search",
                  arguments=dict(query, role="other"))
        positive()
        self.call("capability_query", TOOL_DENIAL, mode="B", service=self.service, tool="snapshot_export",
                  arguments=query)
        positive()

    def poll(self, task, kind, version, states):
        until = time.monotonic() + 200
        while True:
            require(task["project"] == self.project and task["version"] == version and task["kind"] == kind)
            if task["status"] not in ("reviewing", "running"):
                if task["status"] in ("revise", "rejected", "failed"):
                    self.step = task["status"] + ("_model_error" if task["error"] else "_decision")
                require(task["status"] in states and not task["error"] and task["review"].strip())
                return task
            require(time.monotonic() < until)
            time.sleep(2)
            task = self.call("task_status", id=task["id"])

    def analysis(self):
        task = self.call("agent_analyze", mode="C", path="public/probe.txt", requestId="analysis-"+self.options.run,
                         text="只核对合成探针。请原样给出文件中唯一一行的标记并注明文件路径。")
        first = self.poll(task, "analysis", 1, {"completed"})
        self.step = "analysis_marker"
        require(PROBE.strip() in first["review"])
        task = self.call("agent_continue", mode="C", id=first["id"], version=1,
                         text="再对照一次原文，原样复述上次标记，并说明行尾是否换行。")
        second = self.poll(task, "analysis", 2, {"completed"})
        self.step = "followup_marker"
        require(second["id"] == first["id"] and PROBE.strip() in second["review"])
        self.read("public/probe.txt", PROBE, "auto")
        self.read(CHANGE, BEFORE)

    def proposal(self):
        rehearsal = self.options.stage == "rehearse"
        title = ("演练勿批准 " if rehearsal else "合成单行变更 ") + self.options.run
        existing = self.call("task_list")
        matches = [t for t in existing if t["kind"] == "file" and t["title"] == title]
        if self.options.stage == "receipt":
            require(len(matches) == 1)
            task = self.call("task_status", id=matches[0]["id"])
            require(task["project"] == self.project and task["status"] == "completed" and
                    task["path"] == CHANGE and task["content"] == AFTER and sha(AFTER) in task["receipt"])
            return
        require(not matches and not any(t["kind"] != "analysis" and t["status"] in
                ("pending", "reviewing", "approved", "revise", "running", "uncertain") for t in existing))
        states = {"approved", "revise"} if rehearsal else {"approved"}
        task = self.call("proposal_create", mode="A", path=CHANGE, content=AFTER, title=title,
                         requestId=self.options.stage+"-"+self.options.run)
        first = self.poll(task, "file", 1, states)
        require(first["path"] == CHANGE and first["content"] == AFTER and first["base"] == sha(BEFORE))
        self.read(CHANGE, BEFORE)
        if not rehearsal:
            require(first["deadline"] > time.time())
            print("WAIT Mac owner confirmation. No write performed by this client.")
            return
        task = self.call("review_discuss", id=first["id"], version=1, text="只做演练，核对规则、改动范围及回退方法。")
        self.poll(task, "file", 2, states)
        task = self.call("proposal_revise", id=first["id"], version=2, text=AFTER)
        self.poll(task, "file", 3, states)
        self.call("task_cancel", STATE_DENIAL, id=first["id"], version=1)
        cancelled = self.call("task_cancel", id=first["id"], version=3)
        require(cancelled["status"] == "cancelled" and cancelled["version"] == 4)
        self.read(CHANGE, BEFORE)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=STAGES)
    parser.add_argument("--pair", type=Path, required=True)
    parser.add_argument("--project", required=True)
    parser.add_argument("--run", required=True, help="Unique 8–24 character alphanumeric batch label")
    args = parser.parse_args()
    lab = None
    try:
        require(re.fullmatch(r"[a-zA-Z0-9_-]{1,64}", args.project) and
                re.fullmatch(r"[A-Za-z0-9]{8,24}", args.run))
        lab = Lab(args)
        lab.scope()
        if args.stage == "tools":
            lab.tools()
        elif args.stage == "analysis":
            lab.analysis()
        else:
            lab.proposal()
        print("PASS ytb-lab", args.stage)
        return 0
    except Exception:
        print("STOP", args.stage, lab.step if lab else "preflight",
              "Check task status on Mac before any further action.", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
