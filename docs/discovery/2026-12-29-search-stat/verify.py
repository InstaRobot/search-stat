"""Verify discovery links, traceability and local plan invariants, offline."""
import json
import re
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLAN = HERE.parents[1] / "plans/20261229-search-stat.md"


def load_json(name):
    return json.loads((HERE / name).read_text(encoding="utf-8"))


def read(path):
    return path.read_text(encoding="utf-8")


def verify_links():
    count = 0
    for path in [*HERE.rglob("*.md"), PLAN]:
        raw = read(path)
        assert not re.search(r"\b(undefined|ENRICH-ME|TBD)\b|\[object Object\]", raw), path
        assert sum(line.startswith(chr(96) * 3) for line in raw.splitlines()) % 2 == 0, path
        for url in re.findall(r"\[[^\]\n]+\]\(([^)\n]+)\)", raw):
            if url.startswith(("http:", "https:", "#")):
                continue
            target = (path.parent / url.split("#")[0]).resolve()
            assert target.exists(), (path, url)
            count += 1
    return count


def verify_plan():
    data = load_json("13-tickets.json")
    assert data["testing_approach"] == "tdd" and data["mode"] == "greenfield"
    tasks = data["tickets"]
    spec = read(HERE / "02-tech-spec.md")
    prd = read(HERE / "01-prd.md")
    tickets_md = read(HERE / "13-tickets.md")
    plan = read(PLAN)
    start, body = plan.split("## Implementation Steps\n")
    body, end = body.split("\n## Technical Details")
    assert "- [ ]" not in start + end
    parts = re.split(r"(?m)^### Task (\d+): ", body)[1:]
    assert [int(n) for n in parts[::2]] == list(range(1, 29))
    steps = parts[1::2]
    assert len(tasks) == 26 and len(steps) == len(tasks) + 2
    assert steps[-2].startswith("Verify acceptance criteria")
    assert steps[-1].startswith("Update documentation")
    for section in steps:
        assert "**Files:**" in section
        assert section.index("write tests for new") < section.index("write tests for error")
        assert section.strip().endswith("run validation commands - must pass before next task")
    seen, acs = set(), set()
    assert sum(t["estimate_hours"] for t in tasks) == data["total_estimate_hours"] == 105
    for index, (task, step) in enumerate(zip(tasks, steps), start=1):
        tid, fr = task["id"], task["fr"]
        assert tid == f"T-{100 + index}" and fr == f"FR-{index:03}"
        assert tid not in seen and set(task["depends_on"]) <= seen
        assert set(task["blocks"]) == {x["id"] for x in tasks if tid in x["depends_on"]}
        assert task["epic"] in {e["id"] for e in data["epics"]}
        seen.add(tid)
        assert f"#### {fr} · {task['goal']}" in spec
        assert f"| {fr} | {task['goal']} | {tid} |" in prd
        assert tickets_md.count(f"#### {tid} ·") == 1
        assert step.startswith(task["title"]) and task["reference"] in step
        assert step.count(f"(source: {tid})") == 1 and plan.count(f"(source: {tid})") == 1
        assert step.index("write tests for error") < step.index(task["description"])
        assert all(dep in step for dep in task["depends_on"])
        assert all(path in step and path in tickets_md for path in task["file_paths"])
        assert len(task["acceptance_criteria"]) == 2
        for ac in task["acceptance_criteria"]:
            aid = ac["id"]
            assert aid.startswith("AC-" + fr[3:] + "-") and aid not in acs
            acs.add(aid)
            assert ac["test_path"] in task["file_paths"]
            for doc in (spec, tickets_md, step):
                assert doc.count(aid) == 1 and ac["gwt"] in doc, (tid, aid)
                assert ac["test_path"] in doc
    assert len(acs) == 52
    assert set(re.findall(r"AC-\d{3}-\d+", spec)) == acs
    assert len(re.findall(r"^#### FR-\d+", spec, re.M)) == len(tasks)
    return len(steps), len(acs)


def verify_examples():
    tools = {s["name"] for s in load_json("contracts/tools.json")["tools"]}
    assert len(tools) == 6
    examples = load_json("contracts/examples.json")
    assert tools == {r["tool"] for r in examples["cases"]}
    assert tools == {r["tool"] for r in examples["invalid"]}
    protocol = read(HERE / "06-api-contracts.md")
    blocks = [json.loads(x) for x in re.findall(chr(96)*3 + r"json\n(.*?)\n" + chr(96)*3, protocol, re.S)]
    assert len(blocks) == 3
    params = blocks[0]["params"]
    assert dict(tool=params["name"], arguments=params["arguments"], result=blocks[1]) in examples["cases"]
    assert blocks[0] == json.loads(re.findall(chr(96)*3 + r"json\n(.*?)\n" + chr(96)*3, read(PLAN), re.S)[0])
    assert blocks[2]["topRequests"]["phrase"] == blocks[1]["rows"][0]["expression"]
    conf = load_json("00-bootstrap/config.example.json")
    assert len(conf["agents"]) == 2
    assert not conf["wordstat"]["enabled"] and not conf["google_trends_rss"]["enabled"]
    assert len({a["key_file"] for a in conf["agents"]}) == 2


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("Run without -O to enable checks.")
    steps, criteria = verify_plan()
    verify_examples()
    print(f"OK: {steps} steps, {criteria} acceptance criteria, {verify_links()} local links")
