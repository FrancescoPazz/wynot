#!/usr/bin/env python3
"""Measures how often wynot points at the right line.

Each trial takes a real project and the real difference between two of its
commits, then breaks one line of source code that already existed in the older
one and is covered by its tests. wynot is told nothing except the test command.

  uncommitted  all the changes, and the bug, sit in the working tree
  history      the bug is hidden inside one of the commits, others follow

usage: bench.py <wynot binary> <clone> <trials> <seed> <source glob> -- <test command>
"""

import json, os, random, re, signal, subprocess, sys, tempfile, time

MUTATIONS = [
    (r" === ", " !== "), (r" !== ", " === "), (r" == ", " != "), (r" != ", " == "),
    (r" && ", " || "), (r" \|\| ", " && "), (r" and ", " or "), (r" or ", " and "),
    (r" < ", " <= "), (r" > ", " >= "), (r" <= ", " < "), (r" >= ", " > "),
    (r" \+ ", " - "), (r" - 1\b", " - 2"), (r" \+ 1\b", " + 2"), (r"\b0\b", "1"),
    (r"\btrue\b", "false"), (r"\bfalse\b", "true"), (r"\bTrue\b", "False"), (r"\bFalse\b", "True"),
    (r"\bif not ", "if "), (r"\bif \(!", "if ("),
]


def main():
    wynot, repo, trials, seed, glob = sys.argv[1:6]
    test = sys.argv[sys.argv.index("--") + 1:]
    rng = random.Random(int(seed))
    env = dict(os.environ, GIT_AUTHOR_NAME="b", GIT_AUTHOR_EMAIL="b@b", GIT_COMMITTER_NAME="b", GIT_COMMITTER_EMAIL="b@b")

    def git(*a, stdin=None, **kw):
        return subprocess.run(["git", "-C", repo, *a], input=stdin, capture_output=True, text=True, check=True, env=dict(env, **kw)).stdout

    def passes():
        """True, False, or None if the tests hang."""
        p = subprocess.Popen(test, cwd=repo, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
        try:
            return p.wait(90) == 0
        except subprocess.TimeoutExpired:
            os.killpg(p.pid, signal.SIGKILL)
            p.wait()

    git("checkout", "-qf", "--detach", "origin/HEAD")
    tip = git("rev-parse", "HEAD").strip()
    chain = git("rev-list", "--first-parent", "-n", "80", tip).split()
    assert passes(), "the tests must pass to begin with"

    done = 0
    while done < int(trials):
        scenario = ["uncommitted", "history"][done % 2]
        base = chain[rng.randint(10, min(60, len(chain) - 1))]
        git("checkout", "-qf", "--detach", tip)
        files = [f for f in git("ls-files", "--", *glob.split()).split("\n") if f]
        path = rng.choice(files)
        try:
            before = git("show", f"{base}:{path}").split("\n")
        except subprocess.CalledProcessError:
            continue
        lines = open(os.path.join(repo, path)).read().split("\n")
        n = rng.randrange(len(lines))
        line = lines[n]
        if line.lstrip().startswith(("#", "//", "*", "/*", '"""')) or lines.count(line) != 1 or before.count(line) != 1:
            continue
        options = [re.sub(a, b, line, count=1) for a, b in MUTATIONS if re.search(a, line)]
        if not options:
            continue
        mutant = rng.choice(options)

        def broken(text):
            return "\n".join(mutant if l == line else l for l in text.split("\n"))

        original = "\n".join(lines)
        with open(os.path.join(repo, path), "w") as f:
            f.write(broken(original))
        if passes() is not False:  # not covered by the tests, or they hang
            continue
        git("checkout", "-qf", "--detach", base)
        if not passes():  # too old for the installed dependencies
            continue

        culprit = None
        if scenario == "uncommitted":
            git("checkout", "-qf", "--detach", tip)
            git("reset", "-q", "--soft", base)
            with open(os.path.join(repo, path), "w") as f:
                f.write(broken(original))
        else:
            commits = chain[: chain.index(base)][::-1]
            guilty = rng.randrange(len(commits))
            parent = base
            for i, c in enumerate(commits):
                with tempfile.TemporaryDirectory() as tmp:
                    ix = {"GIT_INDEX_FILE": os.path.join(tmp, "index")}
                    git("read-tree", c, **ix)
                    if i >= guilty:
                        blob = git("hash-object", "-w", "--stdin", stdin=broken(git("show", f"{c}:{path}"))).strip()
                        mode = git("ls-files", "-s", "--", path, **ix).split()[0]
                        git("update-index", "--cacheinfo", f"{mode},{blob},{path}", **ix)
                    tree = git("write-tree", **ix).strip()
                    parent = git("commit-tree", tree, "-p", parent, "-m", f"commit {i}").strip()
                if i == guilty:
                    culprit = f"commit {i}"
            git("checkout", "-qf", "--detach", parent)

        with tempfile.TemporaryDirectory() as home:
            t = time.time()
            p = subprocess.run([wynot, "--json", "--yes", *test], cwd=repo, capture_output=True, text=True, env=dict(env, WYNOT_HOME=home))
            took = time.time() - t
        if os.environ.get("BENCH_LOGS"):  # keep what wynot printed, to study misses
            with open(os.path.join(os.environ["BENCH_LOGS"], f"{os.path.basename(repo)}-{seed}-{done}.log"), "w") as f:
                f.write(p.stderr)
        m = re.search(r'^\{\n  "command"', p.stdout, re.M)
        r = json.loads(p.stdout[m.start():]) if m else {"status": "crash", "runs": 0}
        cs = r.get("culprits") or []
        added = [l for c in cs for l in c.get("added") or []]
        if len(cs) == 1 and cs[0].get("path") == path and added == [mutant]:
            verdict = "exact line"
        elif any(c.get("path") == path and mutant in (c.get("added") or []) for c in cs):
            verdict = "right block"
        elif any(c.get("path") == path for c in cs):
            verdict = "right file"
        else:
            verdict = "missed: " + r["status"]
        commit = r.get("commit") or {}
        commit_ok = culprit is None or culprit in (commit.get("subject"), commit.get("Subject"))
        done += 1
        print(json.dumps({
            "project": os.path.basename(os.path.abspath(repo)), "scenario": scenario, "verdict": verdict, "commit_ok": commit_ok,
            "files": r.get("files_changed"), "lines": r.get("lines_changed"), "runs": r["runs"], "seconds": round(took, 1),
            "bug": f"{path}:{n + 1}", "was": line.strip(), "is": mutant.strip(),
            "found": [f"{c.get('path')}:{c.get('line')} +{len(c.get('added') or [])} -{len(c.get('removed') or [])}" for c in cs][:5],
        }), flush=True)
    git("checkout", "-qf", "--detach", tip)


main()
