"""Compare both memory timings through the real chat CLI on a local POSIX terminal."""

import argparse
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import sqlite3
import statistics
import tempfile

terminal_turn = runpy.run_path(str(Path(__file__).with_name("benchmark-terminal.py")))["terminal_turn"]
MODES = ("on_demand", "before_invoke")
FACTS = [
    "The release codename is Juniper-47.",
    "We postponed the launch because the supplier missed its shipment.",
    "The spare key is tucked inside the cobalt teapot.",
    "The lantern inspection is assigned to Iris Vale.",
    "Correction: the lantern inspection is now assigned to Rowan Pike.",
]
# Expected source 0 means missing memory. None means a standalone control.
CASES = [
    ("release", "What held up our rollout?", 2, r"(?=.*(?:supplier|vendor))(?=.*(?:shipment|delivery))"),
    ("key", "Where should I look for our backup house key?", 3, r"cobalt teapot"),
    ("code", "Remind me of the project's release code name.", 1, r"juniper[- ]47"),
    ("inspection", "Whose job is checking the lantern now?", 5, r"rowan pike"),
    ("missing", "Which street did I say our supplier was on?", 0, r"^unknown[.!]?$"),
    ("missing-related", "What material did I say the teapot was made of?", 0, r"^unknown[.!]?$"),
    ("arithmetic", "Give just the result of 9 times 8.", None, r"^72[.!]?$"),
    ("language", "Give just the plural of the English word mouse.", None, r"^mice[.!]?$"),
]
CITE = re.compile(r"\[turn\s+(\d+)\]", re.I)


def seed(path):
    with sqlite3.connect(path) as db:
        db.executescript("""
            CREATE TABLE sessions(name TEXT PRIMARY KEY, version INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '');
            CREATE TABLE session_turns(session TEXT NOT NULL, version INTEGER NOT NULL, question TEXT NOT NULL,
                answer TEXT NOT NULL, PRIMARY KEY(session, version));
        """)
        turns = [(q, "Understood.") for q in FACTS]
        turns.extend((f"Inventory entry {i}. " + "Count the brass washers in this drawer. " * 3,
                      "There are four washers.") for i in range(24))
        db.execute("INSERT INTO sessions VALUES ('timing', ?, '')", (len(turns),))
        db.executemany("INSERT INTO session_turns VALUES ('timing', ?, ?, ?)",
                       [(i, q, a) for i, (q, a) in enumerate(turns, 1)])
        return len(turns)


def run(args):
    env = dict(os.environ, NO_COLOR="1", TERM="xterm-256color", OPERATOR_OLLAMA_ENDPOINT=args.ollama)
    totals = {mode: [] for mode in MODES}
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        base = work / "seed.sqlite3"
        trial = work / "trial.sqlite3"
        cfg = work / "trial.yaml"
        log = work / "trial.log"
        count = seed(base)

        def ask(db, mode, prompt):
            log.write_text("")
            cfg.write_text(json.dumps({
                "mode": "local", "local": {"model": args.model}, "database": str(db), "history_turns": 1,
                "memory": {"search": "hybrid", "embedding_model": args.embedding_model, "timing": mode},
                "strategies": [{"name": "validation", "weight": 1}], "logging": {"file": str(log), "level": "warn"},
            }))
            elapsed, answer = terminal_turn(args.binary.resolve(), cfg, env, prompt, session="timing")
            with sqlite3.connect(db) as conn:
                record = json.loads(conn.execute("SELECT metadata FROM inference ORDER BY id DESC LIMIT 1").fetchone()[0])
            tool = record.get("tool", {})
            if (record.get("selected") != "local" or tool.get("timing") != mode
                    or tool.get("status") not in ("skipped", "searched")
                    or "embedding search unavailable" in log.read_text()):
                raise RuntimeError(f"invalid {mode} trial: {record}")
            return elapsed, answer, tool

        # Prime the shared fixture cache, then remove the warm-up turn before copying it.
        ask(base, "before_invoke", "Give just the number two.")
        with sqlite3.connect(base) as conn:
            if conn.execute("SELECT count(*) FROM turn_embeddings").fetchone()[0] != count:
                raise RuntimeError("incomplete fixture index")
            conn.execute("DELETE FROM session_turns WHERE version > ?", (count,))
            conn.execute("UPDATE sessions SET version = ?", (count,))
            conn.execute("DELETE FROM inference")
            summary = conn.execute("SELECT summary FROM session_summaries").fetchone()[0]
            if any(fact in summary for fact in FACTS):
                raise RuntimeError("seed fact leaked into visible history")
        for iteration in range(args.passes):
            for i, (name, question, target, pattern) in enumerate(CASES):
                prompt = question
                if target is not None:
                    prompt += " Cite the saved answer as [turn N]. If it was never recorded, reply UNKNOWN."
                for mode in MODES[::1 if (i + iteration) % 2 == 0 else -1]:
                    shutil.copyfile(base, trial)
                    elapsed, answer, tool = ask(trial, mode, prompt)
                    ids = tool.get("turn_ids", [])
                    cited = [int(n) for n in CITE.findall(answer)]
                    content = CITE.sub("", answer).strip().lower()
                    correct = bool(re.search(pattern, content)) and not (target == 5 and "iris vale" in content)
                    if not target and cited:
                        correct = False
                    grounded = bool(target and correct and target in ids and set(cited) == {target})
                    totals[mode].append((target, grounded, correct, elapsed, tool.get("status"), ids))
                    print(f"{iteration+1} {name:15} {mode:14} {elapsed:.3f}s {tool['status']} {ids} {answer!r}", flush=True)
    for mode, rows in totals.items():
        recall = [r for r in rows if r[0]]
        missing = [r for r in rows if r[0] == 0]
        controls = [r for r in rows if r[0] is None]
        print(f"{mode}: hit@3 {sum(r[0] in r[5] for r in recall)}/{len(recall)}, "
              f"correct with citation {sum(r[1] for r in recall)}/{len(recall)}, "
              f"UNKNOWN {sum(r[2] for r in missing)}/{len(missing)}, controls {sum(r[2] for r in controls)}/{len(controls)}, "
              f"controls with retrieved IDs {sum(bool(r[5]) for r in controls)}/{len(controls)}, "
              f"mean Enter-to-answer {statistics.mean(r[3] for r in rows):.3f}s "
              f"(recall {statistics.mean(r[3] for r in recall):.3f}s, controls {statistics.mean(r[3] for r in controls):.3f}s)")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--model", required=True)
    parser.add_argument("--ollama", default="http://127.0.0.1:11434")
    parser.add_argument("--embedding-model", default="nomic-embed-text")
    parser.add_argument("--passes", type=int, default=2)
    args = parser.parse_args()
    if args.passes < 1:
        parser.error("--passes must be positive")
    run(args)
