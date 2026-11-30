# Exports a repository's swairm kit state as JSON, using the kit's own code so every derived state is exact.
# Run in the repository's main checkout: python3 kitexport.py <kit dir>
import json, os, sys

sys.path.insert(0, sys.argv[1])
import _lib  # noqa: E402

snap = _lib.Snap()
out = {"base": _lib.BASE, "tickets": [], "questions": []}
for tid in sorted(snap.state):
    t = dict(snap.tickets.get(tid) or {"id": tid, "title": tid})
    t.pop("src", None)
    ov = snap.ov.get(tid) or {}
    wt = snap.wts.get(tid)
    t["kit_state"] = snap.state[tid]
    t["kit_landed"] = (snap.landed.get(tid) or {}).get("sha", "")
    t["kit_bounces"] = ov.get("bounces", 0)
    t["kit_why"] = ov.get("why") or ov.get("reason") or ov.get("verdict") or ""
    t["kit_branch"] = (wt or {}).get("branch", "")
    t["kit_handoff"] = os.path.exists(os.path.join(_lib.ROOT, "handoffs", tid + ".md"))
    out["tickets"].append(t)
for q in _lib.q_all():
    if q.get("state") != "answered":
        out["questions"].append(q)
json.dump(out, sys.stdout, default=str)
