# /// script
# requires-python = ">=3.11"
# ///
"""Live dashboard comparing Claude Code sessions: token usage and key decisions per project.

Usage: server.py [--base REF] [--port N] PROJECT_DIR [PROJECT_DIR ...]
"""

import argparse
import glob
import json
import os
import re
import subprocess
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

CLAUDE_PROJECTS = os.path.expanduser("~/.claude/projects")
SESSIONS = {}
WORKTREES = {}
BASE_REF = "main"
HERE = os.path.dirname(os.path.abspath(__file__))

# Relative price weights (input = 1), from Anthropic's published Opus price ratios.
WEIGHTS = {"input": 1.0, "cache_write": 1.25, "cache_read": 0.1, "output": 5.0}

DECISION_HINT = re.compile(
    r"(跳過|改成|改為|決定|不推薦|考慮過|偏離|取代|instead|skip|deviat|I chose|chose to|rather than|trade-?off)",
    re.I,
)


def short(text, n):
    text = " ".join(str(text).split())
    return text if len(text) <= n else text[: n - 1] + "…"


def read_jsonl(path):
    out = []
    try:
        with open(path, encoding="utf-8") as f:
            for line in f:
                try:
                    out.append(json.loads(line))
                except ValueError:
                    pass
    except OSError:
        pass
    return out


def usage_rows(records, source):
    seen, rows = set(), []
    for o in records:
        if o.get("type") != "assistant":
            continue
        m = o.get("message") or {}
        u, mid = m.get("usage"), m.get("id")
        if not u or mid in seen:
            continue
        seen.add(mid)
        rows.append(
            {
                "ts": o.get("timestamp", ""),
                "source": source,
                "input": u.get("input_tokens", 0) or 0,
                "cache_write": u.get("cache_creation_input_tokens", 0) or 0,
                "cache_read": u.get("cache_read_input_tokens", 0) or 0,
                "output": u.get("output_tokens", 0) or 0,
            }
        )
    return rows


def user_text(o):
    c = (o.get("message") or {}).get("content")
    if isinstance(c, str):
        return c
    if isinstance(c, list):
        return "\n".join(b.get("text", "") for b in c if b.get("type") == "text")
    return ""


def decisions_from(records, actor):
    ev = []
    pending_q = {}
    for o in records:
        ts = o.get("timestamp", "")
        t = o.get("type")
        c = (o.get("message") or {}).get("content")
        if t == "user":
            txt = user_text(o)
            if "<command-name>" in txt:
                name = txt.split("<command-name>")[1].split("<")[0]
                args = txt.split("<command-args>")[1].split("</command-args>")[0] if "<command-args>" in txt else ""
                ev.append({"ts": ts, "kind": "command", "actor": "你", "text": short(f"{name} {args}", 300)})
            elif txt and actor == "main" and not txt.startswith(("Base directory", "<system-reminder>", "Another Claude session", "[Request interrupted", "<local-command", "<task-notification")):
                ev.append({"ts": ts, "kind": "directive", "actor": "你", "text": short(txt, 400)})
            if isinstance(c, list):
                for b in c:
                    if b.get("type") == "tool_result" and b.get("tool_use_id") in pending_q:
                        body = b.get("content")
                        if isinstance(body, list):
                            body = " ".join(x.get("text", "") for x in body if isinstance(x, dict))
                        pending_q.pop(b["tool_use_id"])
                        body = re.sub(r"^.*?have been answered:\s*", "", str(body), flags=re.S)
                        body = re.sub(r"\.?\s*You can now continue.*$", "", body, flags=re.S)
                        ev.append({"ts": ts, "kind": "answer", "actor": "你", "text": short(body, 500)})
            continue
        if t != "assistant" or not isinstance(c, list):
            continue
        who = "主 agent" if actor == "main" else actor
        for b in c:
            bt = b.get("type")
            if bt == "tool_use":
                n, i = b.get("name"), b.get("input") or {}
                if n == "AskUserQuestion":
                    qs = "；".join(q.get("question", "") for q in i.get("questions", []))
                    pending_q[b.get("id")] = short(qs, 200)
                    ev.append({"ts": ts, "kind": "question", "actor": who, "text": short(qs, 600)})
                elif n == "Agent":
                    meta = "/".join(x for x in (i.get("subagent_type"), i.get("model"), i.get("effort")) if x) or "default"
                    ev.append({"ts": ts, "kind": "delegate", "actor": who, "text": short(f"[{meta}] {i.get('description', '')}", 300)})
                elif n == "SendMessage":
                    ev.append({"ts": ts, "kind": "delegate", "actor": who, "text": short(f"→ worker: {i.get('summary') or i.get('message', '')}", 300)})
                elif n == "Skill":
                    ev.append({"ts": ts, "kind": "skill", "actor": who, "text": short(f"{i.get('skill')} {i.get('args', '')}", 200)})
            elif bt == "text":
                for para in re.split(r"\n\s*\n", b.get("text", "")):
                    if not para.lstrip().startswith("❓") and DECISION_HINT.search(para):
                        ev.append({"ts": ts, "kind": "judgement", "actor": who, "text": short(para, 500)})
    return ev


def transcript_dir(project):
    # Claude Code names a project's transcript folder after its path, with "/" and "." turned into "-".
    return os.path.join(CLAUDE_PROJECTS, re.sub(r"[/.]", "-", os.path.realpath(project)))


def git_commits(wt):
    probe = subprocess.run(["git", "-C", wt, "rev-parse", "--verify", "--quiet", BASE_REF], capture_output=True)
    revs = [f"{BASE_REF}..HEAD"] if probe.returncode == 0 else ["-n", "50"]
    try:
        out = subprocess.run(
            ["git", "-C", wt, "log", "--format=%cI%x1f%h%x1f%s", *revs],
            capture_output=True, text=True, timeout=5,
        ).stdout
    except (OSError, subprocess.SubprocessError):
        return []
    ev = []
    for line in out.splitlines():
        parts = line.split("\x1f")
        if len(parts) == 3:
            ev.append({"ts": parts[0], "kind": "commit", "actor": "git", "text": f"{parts[1]} {parts[2]}"})
    return ev


def git_tags(wt):
    try:
        return subprocess.run(["git", "-C", wt, "tag", "--points-at", "HEAD"], capture_output=True, text=True, timeout=5).stdout.split()
    except (OSError, subprocess.SubprocessError):
        return []


def subagent_label(path, index):
    for o in read_jsonl(path):
        if o.get("type") == "user":
            m = re.search(r"issues/(\d+)-", user_text(o))
            if m:
                return f"ticket {m.group(1)}"
            break
    return f"worker {index}"


def collect():
    data = {"weights": WEIGHTS, "order": list(SESSIONS), "base": BASE_REF, "sessions": {}}
    for s, d in SESSIONS.items():
        rows, events, sources = [], [], []
        mains = sorted(glob.glob(f"{d}/*.jsonl"), key=os.path.getmtime)
        for mp in mains:
            recs = read_jsonl(mp)
            rows += usage_rows(recs, "main")
            events += decisions_from(recs, "main")
            subs = sorted(glob.glob(f"{mp[:-6]}/subagents/*.jsonl"), key=os.path.getctime)
            for idx, sp in enumerate(subs, 1):
                label = "sub: " + subagent_label(sp, idx)
                srecs = read_jsonl(sp)
                rows += usage_rows(srecs, label)
                events += [e for e in decisions_from(srecs, label) if e["kind"] in ("question", "delegate", "judgement")]
        events += git_commits(WORKTREES[s])
        rows.sort(key=lambda r: r["ts"])
        events.sort(key=lambda e: e["ts"])
        by_source = {}
        for r in rows:
            agg = by_source.setdefault(r["source"], {"source": r["source"], "calls": 0, "input": 0, "cache_write": 0, "cache_read": 0, "output": 0})
            agg["calls"] += 1
            for k in WEIGHTS:
                agg[k] += r[k]
        data["sessions"][s] = {
            "rows": rows,
            "sources": list(by_source.values()),
            "events": events,
            "tags": git_tags(WORKTREES[s]),
        }
    return data


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path.startswith("/api/data"):
            body = json.dumps(collect(), ensure_ascii=False).encode()
            ctype = "application/json; charset=utf-8"
        elif self.path in ("/", "/index.html"):
            with open(os.path.join(HERE, "index.html"), "rb") as f:
                body = f.read()
            ctype = "text/html; charset=utf-8"
        else:
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


def main():
    global BASE_REF
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("projects", nargs="+", help="project directories whose Claude Code sessions to compare")
    ap.add_argument("--base", default="main", help="git ref whose commits are excluded from the timeline (default: main)")
    ap.add_argument("--port", type=int, default=8765)
    args = ap.parse_args()
    BASE_REF = args.base
    if len(args.projects) > 3:
        ap.error("at most 3 projects: the chart has three distinguishable line colours")
    for p in args.projects:
        p = os.path.abspath(os.path.expanduser(p))
        name = os.path.basename(p.rstrip("/"))
        if name in SESSIONS:
            ap.error(f"two projects share the name {name!r}")
        SESSIONS[name] = transcript_dir(p)
        WORKTREES[name] = p
        if not os.path.isdir(SESSIONS[name]):
            print(f"warning: no transcripts yet at {SESSIONS[name]}")
    print(f"session dashboard on http://127.0.0.1:{args.port}")
    ThreadingHTTPServer(("127.0.0.1", args.port), Handler).serve_forever()


if __name__ == "__main__":
    main()
