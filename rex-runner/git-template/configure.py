"""Materialize the runner's public Git policy in its clone template."""

import json
import re
import subprocess
import sys
import tempfile
from pathlib import Path

POLICY = "feedbackkit-public-policy.json"
INCLUDES = "feedbackkit-public.gitconfig"
IDENTITY = "feedbackkit-public-identity.gitconfig"
REPO = re.compile(r"[A-Za-z0-9-]+/[A-Za-z0-9_.-]+")


def git_config(path, *args, check=True, **kwargs):
    return subprocess.run(["git", "config", "--file", path, *args], check=check, **kwargs)


def write_file(path, write):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
        staged = Path(tmp.name)
    try:
        write(staged)
        staged.replace(path)
    finally:
        staged.unlink(missing_ok=True)


def install(config_path, template):
    try:
        policy = json.loads(config_path.read_bytes()).get("public_git") or {}
    except FileNotFoundError:
        policy = {}
    repos = policy.get("repos", [])
    emails = policy.get("allowed_emails", [])
    identity = policy.get("identity", {})
    if not isinstance(repos, list) or any(not isinstance(repo, str) or not REPO.fullmatch(repo) for repo in repos):
        raise ValueError("public_git.repos must be a list of GitHub owner/repo names")
    if not isinstance(emails, list) or any(not isinstance(email, str) or not email.strip() for email in emails):
        raise ValueError("public_git.allowed_emails must be a list of addresses")
    if repos and (not identity.get("name") or identity.get("email") not in emails):
        raise ValueError("public_git.identity needs a name and an allowed email")

    template.mkdir(parents=True, exist_ok=True)

    def write_identity(path):
        if repos:
            for field in ("name", "email"):
                git_config(path, "user." + field, identity[field], check=True)

    def write_includes(path):
        for repo in repos:
            pattern = "".join(f"[{c.lower()}{c.upper()}]" if c.isalpha() else c for c in repo)
            for prefix in ("git@github.com:", "https://github.com/", "https://*@github.com/", "ssh://git@github.com/"):
                for suffix in ("", ".git"):
                    condition = f"includeIf.hasconfig:remote.*.url:{prefix}{pattern}{suffix}.path"
                    git_config(path, "--add", condition, IDENTITY, check=True)

    write_file(template / IDENTITY, write_identity)
    write_file(template / INCLUDES, write_includes)
    write_file(template / POLICY, lambda path: path.write_text(json.dumps({"repos": repos, "allowed_emails": emails})))
    root_config = template / "config"
    existing = git_config(root_config, "--get-all", "include.path", capture_output=True, text=True, check=False)
    if INCLUDES not in existing.stdout.splitlines():
        git_config(root_config, "--add", "include.path", INCLUDES, check=True)


if __name__ == "__main__":
    install(Path(sys.argv[1]), Path(sys.argv[2]))
