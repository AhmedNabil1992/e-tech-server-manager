#!/usr/bin/env python3
"""Writes CHANGELOG.md from the git history. Do not edit CHANGELOG.md by hand.

Commits are grouped by release (v* tag), and unreleased ones by day. The first
word of a commit's subject picks its section.
"""

import re
import subprocess

REPO = "https://github.com/MagdyElsayyad/mg-server-manager"

SECTIONS = [
    ("Added", r"(add|feat|create|support|introduce|allow)"),
    ("Fixed", r"(fix|correct|repair|resolve|let)"),
    ("Security", r"(harden|secure|security)"),
    ("Removed", r"(remove|drop|delete)"),
    ("Dependencies", r"(bump|upgrade)"),
    ("Changed", r""),
]
# Subjects that tell a reader nothing, and the changelog's own commits.
SKIP = r"(?i)^(merge |update changelog|init$|uuu$|(docs )?updates?$)"


def git(*args):
    return subprocess.run(
        ["git", *args], check=True, capture_output=True, text=True, encoding="utf-8"
    ).stdout


def main():
    log = git("log", "--no-merges", "--date=short", "--decorate-refs=refs/tags/v*",
              "--format=%h%x09%ad%x09%D%x09%s")
    releases = {}  # title -> section -> lines, newest first
    version = None
    for line in log.splitlines():
        sha, date, refs, subject = line.split("\t", 3)
        tag = re.search(r"tag: v([^,]+)", refs)
        if tag:
            version = f"{tag[1]} - {date}"
        if re.search(SKIP, subject):
            continue
        section = next(n for n, verb in SECTIONS if re.match(rf"(?i){verb}(?![a-z])" if verb else "", subject))
        text = re.sub(r"^\w+(\([^)]*\))?!?:\s*", "", subject)
        text = text[:1].upper() + text[1:]
        text = text.replace("<", "&lt;")
        releases.setdefault(version or date, {}).setdefault(section, []).append(
            f"- {text} ([{sha}]({REPO}/commit/{sha}))"
        )

    out = ["# Changelog", "", "Generated from the git history; do not edit by hand."]
    for title, sections in releases.items():
        out += ["", f"## {title}"]
        for name, _ in SECTIONS:
            if name in sections:
                out += ["", f"### {name}", "", *sections[name]]
    with open("CHANGELOG.md", "w", encoding="utf-8", newline="\n") as f:
        f.write("\n".join(out) + "\n")


if __name__ == "__main__":
    main()
