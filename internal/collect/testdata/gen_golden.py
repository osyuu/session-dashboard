# /// script
# requires-python = ">=3.11"
# ///
"""Regenerate golden.json from the original Python dashboard (server.py).

Restore server.py first with
    git show 816f8fd:server.py > server.py
then run from the repo root:
    uv run --no-project python internal/collect/testdata/gen_golden.py
"""

import importlib.util
import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))

spec = importlib.util.spec_from_file_location("server", os.path.join(REPO, "server.py"))
server = importlib.util.module_from_spec(spec)
spec.loader.exec_module(server)

with tempfile.TemporaryDirectory() as tmp:
    subprocess.run(["sh", os.path.join(HERE, "mkworld.sh"), tmp], check=True)
    root = os.path.realpath(tmp)
    server.CLAUDE_PROJECTS = os.path.join(root, "claude")
    server.BASE_REF = "main"
    for name in ("alpha", "beta"):
        p = os.path.join(root, "repos", name)
        server.SESSIONS[name] = server.transcript_dir(p)
        server.WORKTREES[name] = p
    data = server.collect()

# The Go snapshot names the compared unit "projects" (see GLOSSARY.md).
data["projects"] = data.pop("sessions")
with open(os.path.join(HERE, "golden.json"), "w", encoding="utf-8") as f:
    json.dump(data, f, ensure_ascii=False, indent=1, sort_keys=True)
    f.write("\n")
print("wrote golden.json", file=sys.stderr)
