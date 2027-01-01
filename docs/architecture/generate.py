#!/usr/bin/env python3
"""Writes the pictures of docs/architecture.md, one SVG for each use case.

Run:  python3 docs/architecture/generate.py

Python standard library only. The output is deterministic: the same input gives the same bytes.
The numbers in a picture are the numbers of the steps of that case in docs/architecture.md:
change both together. A place of a step is the name of a box or of an arrow of the layout.
"""
import html
import pathlib

OUT = pathlib.Path(__file__).resolve().parent

STYLE = """
text{fill:#0b0f0d;font:15px system-ui,-apple-system,"Segoe UI",sans-serif}
.h{font-weight:800;font-size:17px}.on{fill:#04140d}.l{font-size:14px}
.bg{fill:#fff}.box{fill:#fff;stroke:#0b0f0d;stroke-width:2}.pod{fill:none;stroke:#46524c;stroke-width:1.5;stroke-dasharray:3 4}
.audit{fill:#00a86b}.quota{fill:#ffd23f}.atom{fill:#ffd6e0}
.dash{stroke-dasharray:7 5}.dim{opacity:.3}
.e{fill:none;stroke:#0b0f0d;stroke-width:2.5}.head{fill:#0b0f0d}
.hot .e{stroke:#d81b55;stroke-width:4}.hot .head{fill:#d81b55}
.bd circle{fill:#d81b55;stroke:#fff;stroke-width:2}.bd text{fill:#fff;font-weight:800;font-size:15px;text-anchor:middle}
@media (prefers-color-scheme:dark){
text{fill:#eef7f2}.on{fill:#04140d}
.bg{fill:#04140d}.box{fill:#04140d;stroke:#cfe3d8}.pod{stroke:#a9bdb3}
.audit{fill:#00a86b}.quota{fill:#ffd23f}.atom{fill:#ffd6e0}
.e{stroke:#cfe3d8}.head{fill:#cfe3d8}
.hot .e{stroke:#ff7d9f}.hot .head{fill:#ff7d9f}
}
"""


def box(x, y, w, h, title, *rows, fill="", dashed=False):
    """A box. A row is a string (plain text) or (colour, string) for a coloured chip."""
    return dict(x=x, y=y, w=w, h=h, title=title, rows=rows, fill=fill, dashed=dashed)


def arrow(d, label="", at=(0, 0), both=False):
    return dict(d=d, label=label, at=at, both=both)


GO_ROWS = (("quota", "quota library"), ("audit", "emitter library"), ("atom", "drivers: any store, NATS"))

# A layout: its size, its boxes, its arrows, and where the number of a step on an arrow goes
# (x, y, and the shift of each further number at the same place). On a box the numbers sit on its top edge.
BOTH = dict(
    size=(880, 372),
    boxes=dict(
        go=box(10, 24, 240, 150, "Product in Go", *GO_ROWS),
        cnt=box(10, 238, 240, 96, "Counters", "used this period", ("atom", "driver: any store")),
        queue=box(306, 24, 112, 310, "Queue", "NATS", "", "keeps each", "message until", "the writer", "says done"),
        writer=box(488, 24, 166, 130, "audit-writer", "checks,", "drops repeats", fill="audit"),
        seal=box(488, 238, 166, 96, "audit-seal", "seals and", "signs", fill="audit"),
        bucket=box(714, 24, 156, 150, "Log (bucket)", "usage log", "audit log", "signed points"),
        kms=box(714, 238, 156, 96, "Keys", "AWS KMS"),
    ),
    arrows=dict(
        count=arrow("M100 174V234", both=True),
        gosend=arrow("M250 70H302", "send", (261, 60)),
        take=arrow("M418 70H484", "take", (436, 60)),
        write=arrow("M654 70H710", "write", (662, 60)),
        seal=arrow("M571 154V234", both=True),
        keys=arrow("M654 286H710", both=True),
    ),
    badges=dict(count=(130, 206, 30, 0), gosend=(276, 88, 0, 30), take=(452, 88, 0, 30), write=(684, 88, 0, 30), seal=(601, 196, 30, 0)),
)

GO = dict(
    size=(880, 372),
    boxes=dict(
        bill=box(10, 24, 250, 80, "Admin tool or page", "billing, support"),
        go=box(10, 180, 250, 154, "Product in Go", *GO_ROWS),
        cnt=box(390, 180, 220, 96, "Counters", "used this period", ("atom", "driver: any store")),
        db=box(390, 24, 220, 100, "Product's database", "each customer's", "own limit"),
        queue=box(660, 24, 210, 100, "audit's queue", "who changed what", fill="audit"),
    ),
    arrows=dict(
        ask=arrow("M135 104V176", "ask, change", (150, 146)),
        limit=arrow("M260 196H320V74H386", "limit", (328, 66), both=True),
        count=arrow("M260 245H386", "count", (300, 268), both=True),
        report=arrow("M260 310H765V128", "report", (700, 300)),
    ),
    badges=dict(ask=(104, 140, 0, 30), limit=(320, 130, 0, 30), count=(350, 245, -30, 0), report=(765, 210, 0, 30)),
)

POD = dict(
    size=(880, 372),
    pods=[(10, 24, 540, 330, "Pod of a product that is not in Go")],
    boxes=dict(
        prod=box(28, 80, 190, 100, "Product", "Kotlin, Java, ...", "plain calls"),
        side=box(328, 80, 204, 124, "quota-sidecar", ("quota", "quota library"), ("audit", "emitter library")),
        drv=box(328, 250, 204, 86, "Drivers", ("atom", "any store, NATS")),
        cnt=box(650, 80, 220, 124, "Counter store", "used this period,", "each customer's", "own limit"),
    ),
    arrows=dict(
        sock=arrow("M218 130H324", "local socket", (229, 120), both=True),
        sd=arrow("M430 204V246", both=True),
        count=arrow("M532 292H760V208", "count", (700, 284), both=True),
    ),
    badges=dict(sock=(270, 150, 30, 0), sd=(456, 228, 30, 0), count=(610, 292, 30, 0)),
)

# slug, layout, title, what the picture shows (alt text), lit boxes, the place of each step, lit arrows beyond those
CASES = [
    ("limited-and-billed", BOTH, "Limited and billed",
     "A Go product asks quota, which counts in the product's store, then sends a usage record through a queue to audit-writer, which seals it and writes the usage log.",
     "go cnt queue writer seal bucket kms", "go count go gosend take seal write", "keys"),
    ("one-more", POD, "May this customer do one more?",
     "A product that is not in Go asks quota-sidecar over a local socket in its pod. The sidecar counts in the counter store through a driver.",
     "prod side drv cnt", "sock sd count prod", ""),
    ("go-asks", GO, "A Go product asks itself",
     "A Go product calls the quota library inside it, which reads the customer's limit from the product's database and counts in the counter store.",
     "go cnt db", "go limit count", ""),
    ("limit-reached", GO, "The limit is reached",
     "A Go product asks, the counter store refuses the add at the ceiling, and the product refuses the customer.",
     "go cnt", "go count go go", ""),
    ("how-much-left", GO, "How much is left?",
     "An admin tool asks the product, which reads limits from its database and counters from the counter store through the quota library.",
     "bill go cnt db", "ask go limit count bill", ""),
    ("change-limit", GO, "Change a customer's limit",
     "An admin tool asks the product to change a limit. The quota library stores it in the product's database, and the product reports the change to audit.",
     "bill go db queue", "ask go limit report db", ""),
    ("store-down", GO, "The counter store does not answer",
     "A Go product asks, the counter store does not answer, and the fail mode of the meter decides whether the work runs.",
     "go cnt", "go count go go", ""),
]


def esc(s):
    return html.escape(s, quote=True)


def text(x, y, s, cls=""):
    return f'<text x="{x}" y="{y}" class="{cls}">{esc(s)}</text>' if s else ""


def draw_box(b, dim):
    x, y, w, h, fill = b["x"], b["y"], b["w"], b["h"], b["fill"]
    cls = "box" + (" dash" if b["dashed"] else "")
    on = "on" if fill else ""
    out = [f'<g class="{"dim" if dim else "lit"}">', f'<rect class="{cls}" x="{x}" y="{y}" width="{w}" height="{h}"/>']
    if fill:
        out.append(f'<rect class="{fill}" x="{x + 2}" y="{y + 2}" width="{w - 4}" height="{h - 4}"/>')
    out.append(text(x + 12, y + 27, b["title"], ("h " + on).strip()))
    ry = y + 36
    for row in b["rows"]:
        if isinstance(row, tuple):
            colour, label = row
            out.append(f'<rect class="{colour}" x="{x + 10}" y="{ry}" width="{w - 20}" height="26"/>')
            out.append(text(x + 17, ry + 18, label, "l on"))
            ry += 31
        else:
            out.append(text(x + 12, ry + 13, row, on))
            ry += 20
    out.append("</g>")
    return "".join(out)


def head(tip, before):
    """The head of an arrow that ends at tip and comes from the direction of before."""
    (x, y), (px, py) = tip, before
    dx = (x > px) - (x < px)
    dy = (y > py) - (y < py)
    bx, by = x - 11 * dx, y - 11 * dy
    return f'<path class="head" d="M{x} {y}L{bx - 6 * dy} {by - 6 * dx}L{bx + 6 * dy} {by + 6 * dx}Z"/>'


def points(d):
    """The points of a path of M, H and V commands."""
    pts, i, cmds = [], 0, []
    for c in d:
        if c in "MHV":
            cmds.append([c, ""])
        else:
            cmds[-1][1] += c
    for c, arg in cmds:
        if c == "M":
            pts.append(tuple(int(v) for v in arg.split()))
        elif c == "H":
            pts.append((int(arg), pts[-1][1]))
        else:
            pts.append((pts[-1][0], int(arg)))
    return pts


def draw_arrow(a, hot):
    pts = points(a["d"])
    out = [f'<g class="{"hot" if hot else "dim"}">', f'<path class="e" d="{a["d"]}"/>', head(pts[-1], pts[-2])]
    if a["both"]:
        out.append(head(pts[0], pts[1]))
    out.append(text(a["at"][0], a["at"][1], a["label"], "l"))
    out.append("</g>")
    return "".join(out)


def svg(size, title, desc, body):
    w, h = size
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" width="{w}" height="{h}" role="img" aria-labelledby="t d">\n'
            f'<title id="t">{esc(title)}</title>\n<desc id="d">{esc(desc)}</desc>\n'
            f'<style>{STYLE}</style>\n<rect class="bg" width="{w}" height="{h}"/>\n' + "\n".join(body) + "\n</svg>\n")


def picture(layout, title, desc, lit, places, more):
    lit, places = lit.split(), places.split()
    hot = {p for p in places if p in layout["arrows"]} | set(more.split())
    body = []
    for x, y, w, h, label in layout.get("pods", []):
        body.append(f'<rect class="pod" x="{x}" y="{y}" width="{w}" height="{h}"/>' + text(x + 16, y + 30, label, "l"))
    # Dimmed arrows first, so that a hot arrow is on top of a dimmed one that shares its way.
    for name, a in sorted(layout["arrows"].items(), key=lambda kv: kv[0] in hot):
        body.append(draw_arrow(a, name in hot))
    for name, b in layout["boxes"].items():
        body.append(draw_box(b, name not in lit))
    seen = {}
    for number, place in enumerate(places, 1):
        k = seen[place] = seen.get(place, -1) + 1
        if place in layout["boxes"]:
            b = layout["boxes"][place]
            x, y, dx, dy = b["x"] + b["w"] - 14, b["y"], -29, 0
        else:
            x, y, dx, dy = layout["badges"][place]
        body.append(f'<g class="bd" transform="translate({x + k * dx} {y + k * dy})"><circle r="13"/><text y="5">{number}</text></g>')
    return svg(layout["size"], title, desc, body)


def overview():
    """Narrow and tall, so that it stays readable on a phone."""
    body = [
        draw_box(box(10, 20, 220, 60, "A product"), False),
        draw_box(box(286, 20, 220, 118, "quota", "before the work:", "one more allowed?", fill="quota"), False),
        draw_box(box(10, 190, 220, 80, "The work", "only after a yes"), False),
        draw_box(box(10, 344, 220, 118, "audit", "after the work:", "records what", "was used", fill="audit"), False),
        draw_box(box(286, 190, 220, 80, "Counters", "used this period"), False),
        draw_box(box(286, 344, 220, 118, "Log", "what happened,", "what was used;", "bills come from it"), False),
        draw_arrow(arrow("M230 50H282", both=True), True),
        draw_arrow(arrow("M390 138V186", both=True), True),
        draw_arrow(arrow("M120 80V186"), True),
        draw_arrow(arrow("M120 270V340"), True),
        draw_arrow(arrow("M230 400H282"), True),
    ]
    for number, (x, y) in enumerate([(256, 50), (120, 134), (120, 306)], 1):
        body.append(f'<g class="bd" transform="translate({x} {y})"><circle r="15"/><text y="5">{number}</text></g>')
    return svg((516, 482), "quota before the work, audit after it",
               "A product asks quota before the work, does the work only after a yes, then records the use with audit.", body)


def main():
    (OUT / "overview.svg").write_text(overview(), encoding="utf-8", newline="\n")
    for slug, layout, title, desc, lit, places, more in CASES:
        (OUT / f"{slug}.svg").write_text(picture(layout, title, desc, lit, places, more), encoding="utf-8", newline="\n")


if __name__ == "__main__":
    main()
