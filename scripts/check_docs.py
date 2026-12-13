#!/usr/bin/env python3
"""Checks that documentation and examples haven't drifted. Run from anywhere."""
import os
import re
import subprocess
import sys

os.chdir(os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
tracked = subprocess.run(["git", "ls-files"], capture_output=True, text=True, check=True).stdout.split()
tracked = [f for f in tracked if os.path.exists(f)]
problems = []


def slug(heading):
    return re.sub(r"[^\w\- ]", "", heading.strip().lower()).replace(" ", "-")


def anchors(path):
    with open(path, encoding="utf-8") as f:
        return {slug(h) for h in re.findall(r"^#+ (.*)$", f.read(), re.M)}


# Archived plans point at things that no longer exist, by design.
for doc in (f for f in tracked if f.endswith(".md") and not f.startswith("docs/plans/archive/")):
    with open(doc, encoding="utf-8") as f:
        text = re.sub(r"^```.*?^```", "", f.read(), flags=re.M | re.S)
    for target in re.findall(r"\]\(([^)\s]+)\)", text):
        if "://" in target or target.startswith("mailto:"):
            continue
        path, _, anchor = target.partition("#")
        full = os.path.normpath(os.path.join(os.path.dirname(doc), path)) if path else doc
        if not os.path.exists(full):
            problems.append(f"{doc}: missing {target}")
        elif anchor and full.endswith(".md") and anchor not in anchors(full):
            problems.append(f"{doc}: no heading for {target}")

for script in (f for f in tracked if f.startswith("examples/") and f.endswith(".sh")):
    if subprocess.run(["bash", "-n", script]).returncode:
        problems.append(f"{script}: bash can't parse it")
for script in (f for f in tracked if f.startswith("examples/") and f.endswith(".js")):
    if subprocess.run(["node", "--check", script]).returncode:
        problems.append(f"{script}: node can't parse it")

# "garage" is the wizard's region. Anywhere a reader might copy it, say so.
region = re.compile(r"""(--region[ =]|(AWS_)?(DEFAULT_)?REGION=["']?|region["']?\s*[:=]\s*["']?)garage\b""", re.I)
readers = [f for f in tracked if f == "README.md" or f.startswith(("docs/", "examples/", "garage-tui/README"))]
for doc in (f for f in readers if not f.startswith("docs/plans/")):
    with open(doc, encoding="utf-8") as f:
        for number, line in enumerate(f, 1):
            if region.search(line) and "wizard" not in line:
                problems.append(f'{doc}:{number}: region "garage" without saying it is for wizard clusters')

print("\n".join(problems) or "documentation checks passed")
sys.exit(1 if problems else 0)
