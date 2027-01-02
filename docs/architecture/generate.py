#!/usr/bin/env python3
"""Writes the pictures of docs/architecture.md, one SVG for each use case.

Run:  python3 docs/architecture/generate.py

Python standard library only. The output is deterministic: the same input gives the same bytes.
The numbers in a picture are the numbers of the steps of that case in docs/architecture.md,
and in docs/how-it-works/ for the pictures those pages show: change them together. A place of a
step is the name of a box or of an arrow of the layout.

The pictures that the site's pages show are without audit: a wide form, and name-upright.svg for
a phone. The others are narrow and tall, so that they stay readable on a phone.
A dashed part is planned and not released. A solid part is released, or it is your own.
The part that fails in a case has a dashed outline and the words "no answer" on a strong field.
"""
import html
import pathlib

OUT = pathlib.Path(__file__).resolve().parent

# The drawings pass the rules of the documentation site, which puts a drawing into the page itself: every selector begins with
# the id of the root, and the colours are the properties --dg-* of the site's shared tokens. GitHub shows the file as a picture,
# where nothing defines them, so each use has a plain value. The dark values for GitHub stand in <style data-standalone="">,
# which the site removes. The attribute needs ="" : without it the file is not well-formed XML.
# name: (light, dark)
COLOURS = {
    "text": ("#17141a", "#f3f0f6"),
    "page": ("#ffffff", "#19171c"),
    "line": ("#17141a", "#f3f0f6"),
    "box": ("#ffffff", "#19171c"),
    "box-line": ("#17141a", "#f3f0f6"),
    "planned-line": ("#17141a", "#f3f0f6"),
    "strong": ("#f2b400", "#e0a800"),
    "strong-text": ("#17141a", "#17141a"),
    "neighbour": ("#1d45ad", "#1a3a94"),
    "neighbour-text": ("#ffffff", "#ffffff"),
    "driver": ("#cdebd9", "#1f4d3a"),
    "driver-text": ("#17141a", "#f3f0f6"),
    "step": ("#17141a", "#f3f0f6"),
    "step-text": ("#ffffff", "#19171c"),
    "step-ring": ("#ffffff", "#19171c"),
}


def dg(name):
    return f"var(--dg-{name},{COLOURS[name][0]})"


RULES = (
    ("text", f'fill:{dg("text")};font:15px system-ui,-apple-system,"Segoe UI",sans-serif'),
    (".h", "font-weight:800;font-size:17px"),
    (".l", "font-size:14px"),
    (".on-strong", f"fill:{dg('strong-text')}"),
    (".on-neighbour", f"fill:{dg('neighbour-text')}"),
    (".on-driver", f"fill:{dg('driver-text')}"),
    (".bg", f"fill:{dg('page')}"),
    (".box", f"fill:{dg('box')};stroke:{dg('box-line')};stroke-width:2"),
    (".pod", f"fill:none;stroke:{dg('line')};stroke-width:1.5;stroke-dasharray:2 4"),
    (".neighbour", f"fill:{dg('neighbour')}"),
    (".strong", f"fill:{dg('strong')}"),
    (".driver", f"fill:{dg('driver')}"),
    (".dash", f"stroke:{dg('planned-line')};stroke-dasharray:7 5"),
    (".dim", "opacity:.45"),
    (".box.fail", f"stroke:{dg('box-line')};stroke-width:5;stroke-dasharray:10 7"),
    (".no", f"fill:{dg('strong-text')};font-weight:800;font-size:17px"),
    (".e", f"fill:none;stroke:{dg('line')};stroke-width:2.5"),
    (".head", f"fill:{dg('line')}"),
    (".hot .e", "stroke-width:4"),
    (".bd circle", f"fill:{dg('step')};stroke:{dg('step-ring')};stroke-width:2"),
    (".bd text", f"fill:{dg('step-text')};font-weight:800;font-size:15px;text-anchor:middle"),
)

DARK = ";".join(f"--dg-{name}:{dark}" for name, (_, dark) in COLOURS.items())


def svg(name, size, title, desc, body):
    """The whole file of one drawing. name makes its ids, which are unique among all drawings."""
    root, (w, h) = f"q-{name}", size
    rules = "\n".join(f"#{root} {selector}{{{rule}}}" for selector, rule in RULES)
    return (f'<svg xmlns="http://www.w3.org/2000/svg" id="{root}" viewBox="0 0 {w} {h}" width="{w}" height="{h}" role="img" '
            f'aria-labelledby="{root}-t {root}-d">\n'
            f'<title id="{root}-t">{esc(title)}</title>\n<desc id="{root}-d">{esc(desc)}</desc>\n'
            f'<style>\n{rules}\n</style>\n'
            f'<style data-standalone="">@media (prefers-color-scheme:dark){{#{root}{{{DARK}}}}}</style>\n'
            f'<rect class="bg" width="{w}" height="{h}"/>\n' + "\n".join(body) + "\n</svg>\n")


WIDTH = 520


def box(x, y, w, h, title, *rows, fill="", dashed=False, chips=(), title_at=None, no_answer_at=None):
    """A box. rows are lines of text. A chip is (x, y, w, colour, label, dashed) inside the box."""
    return dict(x=x, y=y, w=w, h=h, title=title, rows=rows, fill=fill, dashed=dashed, chips=chips,
                title_at=title_at or (x + 10, y + 26), no_answer_at=no_answer_at or (x + 10, y + 48))


def failed(b, **changes):
    """The box of a part that does not answer: no fill, a dashed outline and the words "no answer" in place of its lines."""
    return {**b, "fill": "", "rows": (), "failed": True, **changes}


def arrow(d, label="", at=(0, 0), both=False, dashed=False, badge=(0, 0, 0)):
    """An arrow. badge is where a step number goes: x, y and the shift in x of each further one."""
    return dict(d=d, label=label, at=at, both=both, dashed=dashed, badge=badge)


def esc(s):
    return html.escape(s, quote=True)


def text(x, y, s, cls=""):
    return f'<text x="{x}" y="{y}" class="{cls}">{esc(s)}</text>' if s else ""


def draw_box(b, dim):
    x, y, w, h, fill = b["x"], b["y"], b["w"], b["h"], b["fill"]
    cls = "box" + (" dash" if b["dashed"] else "") + (" fail" if b.get("failed") else "")
    on = f"on-{fill}" if fill else ""
    out = [f'<g class="{"dim" if dim else "lit"}">', f'<rect class="{cls}" x="{x}" y="{y}" width="{w}" height="{h}"/>']
    if fill:
        out.append(f'<rect class="{fill}" x="{x + 3}" y="{y + 3}" width="{w - 6}" height="{h - 6}"/>')
    out.append(text(*b["title_at"], b["title"], ("h " + on).strip()))
    for i, row in enumerate(b["rows"]):
        out.append(text(x + 10, y + 48 + 20 * i, row, on))
    if b.get("failed"):
        nx, ny = b["no_answer_at"]
        out.append(f'<rect class="strong" x="{nx - 6}" y="{ny - 18}" width="112" height="25"/>')
        out.append(text(nx, ny, "no answer", "no"))
    for cx, cy, cw, colour, label, dashed in b["chips"]:
        out.append(f'<rect class="box{" dash" if dashed else ""}" x="{cx}" y="{cy}" width="{cw}" height="28"/>')
        if colour:
            out.append(f'<rect class="{colour}" x="{cx + 3}" y="{cy + 3}" width="{cw - 6}" height="22"/>')
        out.append(text(cx + 9, cy + 19, label, f"l on-{colour}" if colour else "l"))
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
    pts, cmds = [], []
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
    cls = "e dash" if a["dashed"] else "e"
    out = [f'<g class="{"hot" if hot else "dim"}">', f'<path class="{cls}" d="{a["d"]}"/>', head(pts[-1], pts[-2])]
    if a["both"]:
        out.append(head(pts[0], pts[1]))
    out.append(text(a["at"][0], a["at"][1], a["label"], "l"))
    out.append("</g>")
    return "".join(out)


def badge(x, y, number):
    return f'<g class="bd" transform="translate({x} {y})"><circle r="13"/><text y="5">{number}</text></g>'


def audit_column(boxes, arrows, product_bottom, y, receiver):
    """The way of a usage report, on the right: to the queue and to audit-writer."""
    if receiver:
        boxes["receiver"] = box(280, y, 230, 80, "audit-receiver", "takes the reports", fill="neighbour", dashed=True)
        arrows["report"] = arrow(f"M390 {product_bottom}V{y - 4}", "report", (402, y - 40), dashed=True,
                                 badge=(368, y - 42, -30))
        arrows["toqueue"] = arrow(f"M390 {y + 80}V{y + 102}", dashed=True, badge=(360, y + 93, -30))
    else:
        arrows["report"] = arrow(f"M390 {product_bottom}V{y + 102}", "report", (402, product_bottom + 29),
                                 badge=(368, product_bottom + 24, -30))
    boxes["queue"] = box(280, y + 106, 230, 62, "Queue", "keeps each report")
    boxes["writer"] = box(280, y + 220, 230, 80, "audit-writer", "writes the logs", fill="neighbour")
    arrows["towriter"] = arrow(f"M390 {y + 168}V{y + 216}", badge=(368, y + 192, -30))


def legend(planned):
    s = "Dashed: planned, not released. Solid: released or yours." if planned else "An older way, still supported."
    return text(10, 20, s, "l")


def normal(caller="Product", tool=False, ask="ask"):
    """The normal way: quota-service and audit-receiver. caller is the program at the top."""
    boxes, arrows, pods = {}, {}, []
    top = 36
    if tool:
        boxes["tool"] = box(10, top, 500, 40, "Page or admin tool")
        arrows["toolask"] = arrow("M130 76V128", "one customer", (142, 108), both=True, badge=(104, 104, -30))
        top = 132
    boxes["caller"] = box(10, top, 500, 90, caller, chips=(
        (20, top + 50, 220, "strong", "quota thin client", False),
        (280, top + 50, 220, "neighbour", "audit thin client", True),
    ))
    y = top + 170
    pods.append((10, y - 10, 240, 182))
    boxes["service"] = box(20, y, 220, 80, "quota-service", "one per product,", "2 or more copies", fill="strong")
    boxes["cdriver"] = box(20, y + 106, 105, 60, "Driver", "counters", fill="driver")
    boxes["ldriver"] = box(135, y + 106, 105, 60, "Driver", "limits", fill="driver")
    boxes["store"] = box(10, y + 220, 240, 80, "Any store", chips=(
        (20, y + 262 - 2, 105, "", "counters", False),
        (135, y + 262 - 2, 105, "", "limits", False),
    ))
    arrows["ask"] = arrow(f"M130 {top + 90}V{y - 4}", ask, (142, y - 40), both=True, badge=(104, y - 42, -30))
    for name, x, side in (("c", 72, -1), ("l", 188, 1)):
        arrows[name + "call"] = arrow(f"M{x} {y + 80}V{y + 104}", both=True, badge=(x + side * 28, y + 93, 0))
        arrows[name + "store"] = arrow(f"M{x} {y + 166}V{y + 216}", both=True, badge=(x + side * 28, y + 194, 0))
    audit_column(boxes, arrows, top + 90, y, receiver=True)
    return dict(size=(WIDTH, y + 314), boxes=boxes, arrows=arrows, pods=pods, planned=True)


def library():
    """An older way: the quota library inside a product written in Go."""
    boxes, arrows = {}, {}
    boxes["caller"] = box(10, 36, 500, 122, "Product in Go", chips=(
        (20, 74, 220, "strong", "quota library", False),
        (280, 74, 220, "neighbour", "emitter library", False),
        (20, 112, 480, "driver", "drivers: any store, queue", False),
    ))
    y = 206
    boxes["counters"] = box(10, y + 30, 115, 100, "Counters", "used this", "period")
    boxes["db"] = box(135, y + 30, 115, 100, "Database", "the product's,", "with limits")
    arrows["cstore"] = arrow(f"M72 158V{y + 26}", both=True, badge=(46, y - 6, 0))
    arrows["lstore"] = arrow(f"M188 158V{y + 26}", both=True, badge=(214, y - 6, 0))
    audit_column(boxes, arrows, 158, y - 76, receiver=False)
    return dict(size=(WIDTH, y + 238), boxes=boxes, arrows=arrows, pods=[], planned=False)


def sidecar():
    """An older way: quota-sidecar in the pod of a product that is not in Go."""
    boxes, arrows = {}, {}
    boxes["caller"] = box(20, 46, 480, 40, "Product, not in Go")
    boxes["sidecar"] = box(20, 138, 480, 124, "quota-sidecar", chips=(
        (30, 176, 220, "strong", "quota services", False),
        (270, 176, 220, "neighbour", "audit's emit service", False),
        (30, 214, 460, "driver", "drivers: any store, queue", False),
    ))
    arrows["socket"] = arrow("M130 86V134", "local socket, in one pod", (142, 118), both=True, badge=(104, 112, -30))
    y = 310
    boxes["store"] = box(10, y, 240, 80, "Any store", chips=(
        (20, y + 40, 105, "", "counters", False),
        (135, y + 40, 105, "", "limits", False),
    ))
    arrows["cstore"] = arrow(f"M72 262V{y - 4}", both=True, badge=(46, y - 24, 0))
    arrows["lstore"] = arrow(f"M188 262V{y - 4}", both=True, badge=(214, y - 24, 0))
    audit_column(boxes, arrows, 262, y - 106, receiver=False)
    return dict(size=(WIDTH, y + 208), boxes=boxes, arrows=arrows, pods=[(10, 36, 500, 236)], planned=False)


def plain(tall):
    """The normal way without audit, in a wide form and in a tall one for phones."""
    boxes, arrows = {}, {}
    if tall:
        size = (360, 476)
        at = dict(caller=(20, 16, 320, 66), service=(20, 160, 320, 80), cdriver=(40, 270, 120, 60),
                  ldriver=(200, 270, 120, 60), store=(20, 362, 320, 100))
        arrows["ask"] = arrow("M100 82V156", "ask", (112, 124), badge=(40, 120, 30))
        arrows["answer"] = arrow("M260 160V86", "yes or no", (180, 124), badge=(290, 120, 30))
        for name, x, bx in (("c", 100, 126), ("l", 260, 286)):
            arrows[name + "call"] = arrow(f"M{x} 240V266", both=True, badge=(bx, 253, 0))
            arrows[name + "store"] = arrow(f"M{x} 330V358", both=True, badge=(bx, 344, 0))
    else:
        # Narrow enough that its text stays readable in the text column of a documentation page.
        size = (726, 220)
        at = dict(caller=(6, 40, 160, 100), service=(256, 40, 160, 100), cdriver=(448, 30, 88, 60),
                  ldriver=(448, 120, 88, 60), store=(564, 20, 158, 180))
        arrows["ask"] = arrow("M166 66H252", "ask", (196, 58), badge=(196, 24, 30))
        arrows["answer"] = arrow("M256 114H170", "yes or no", (180, 138), badge=(238, 114, -29))
        for name, y, y0 in (("c", 60, 60), ("l", 150, 120)):
            arrows[name + "call"] = arrow(f"M416 {y0}H428V{y}H444", both=True, badge=(428, y, 0))
            arrows[name + "store"] = arrow(f"M536 {y}H560", both=True, badge=(549, y - 20, 0))
    sx, sy, sw, sh = at["store"]
    if tall:
        chips = ((40, sy + 38, 120, "", "counters", False), (200, sy + 38, 120, "", "limits", False))
    else:
        chips = ((sx + 16, 46, 126, "", "counters", False), (sx + 16, 136, 126, "", "limits", False))
    boxes["caller"] = box(*at["caller"], "Your program", "with the thin client")
    boxes["service"] = box(*at["service"], "quota-service", "one per product,", "2 or more copies", fill="strong")
    boxes["cdriver"] = box(*at["cdriver"], "Driver", "counters", fill="driver")
    boxes["ldriver"] = box(*at["ldriver"], "Driver", "limits", fill="driver")
    boxes["store"] = box(sx, sy, sw, sh, "Your database", chips=chips,
                         title_at=(sx + 10 if tall else sx + 8, sy + sh - 14 if tall else sy + sh // 2 - 4),
                         no_answer_at=(sx + 170, sy + sh - 14) if tall else (sx + 10, sy + sh // 2 + 18))
    return dict(size=size, boxes=boxes, arrows=arrows, pods=[], planned=None)


AUDIT_PATH = "receiver queue writer"

# slug, layout, title, what the picture shows (alt text), lit boxes, the place of each step, lit arrows beyond those
CASES = [
    ("overview-with-audit", normal(), "The normal way",
     "A product asks its own quota-service before the work, which counts in the store through a driver. After the work the product reports the use to audit-receiver, which is planned, in front of audit's queue and audit-writer.",
     "caller service cdriver ldriver store " + AUDIT_PATH, "ask caller report", "ccall cstore lcall lstore toqueue towriter"),
    ("limited-and-billed", normal(), "Limited and billed",
     "A product asks quota-service, which reads the limit and counts in the store. The product does the work, then reports it to audit-receiver, which is planned and puts it on the queue for audit-writer.",
     "caller service cdriver ldriver store " + AUDIT_PATH, "ask service lstore cstore caller report toqueue writer",
     "ccall lcall towriter"),
    ("how-much-left", normal(tool=True, ask="Usage"), "How much is left?",
     "A page or admin tool asks the product, which asks quota-service for the limits and the counters.",
     "tool caller service cdriver ldriver store", "toolask ask lstore cstore toolask", "ccall lcall"),
    ("change-limit", normal(caller="The program that writes limits", ask="SetLimit"), "Change a customer's limit",
     "A program with the right limits sends the new limit to quota-service, which stores it in its own table. The program reports the change to audit, through audit-receiver, which is planned.",
     "caller service ldriver store " + AUDIT_PATH, "ask service lstore report store", "lcall toqueue towriter"),
    ("service-down-with-audit", normal(), "quota-service does not answer",
     "The product gets no answer from quota-service, repeats once, then does what it has written down: refuse or let pass.",
     "caller service " + AUDIT_PATH, "ask ask caller report", "toqueue towriter"),
    ("exchange-store", normal(), "Exchange the store or its driver",
     "The store driver beside quota-service, or the store, is exchanged. The product and its calls stay as they are.",
     "caller service cdriver ldriver store", "ldriver ccall store ask", "lcall cstore lstore"),
    ("today-library", library(), "An older way: the library in a Go product",
     "A Go product calls the quota library inside it, which counts in the store and reads limits from the product's database. The emitter library sends the usage report to the queue for audit-writer.",
     "caller counters db queue writer", "caller lstore cstore report writer", "towriter"),
    ("today-sidecar", sidecar(), "An older way: quota-sidecar",
     "A product that is not in Go asks quota-sidecar over a local socket in its pod. The sidecar counts in the store, which holds the limits too, and sends usage reports to the queue for audit-writer.",
     "caller sidecar store queue writer", "socket lstore cstore report writer", "towriter"),
]


# the part of a case that does not answer, by the case's slug
FAILS = {"store-down": "store", "service-down": "service", "service-down-with-audit": "service"}


def picture(slug, layout, title, desc, lit, places, more, calm=False):
    lit, places = lit.split(), places.split()
    broken = FAILS.get(slug.removesuffix("-upright"))
    if broken:
        layout = {**layout, "boxes": {**layout["boxes"], broken: failed(layout["boxes"][broken])}}
    hot = {p for p in places if p in layout["arrows"]} | set(more.split())
    body = [] if layout["planned"] is None else [legend(layout["planned"])]
    for x, y, w, h in layout["pods"]:
        body.append(f'<rect class="pod" x="{x}" y="{y}" width="{w}" height="{h}"/>')
    for name, a in sorted(layout["arrows"].items(), key=lambda kv: kv[0] in hot):
        drawn = draw_arrow(a, name in hot or calm)
        body.append(drawn.replace('class="hot"', 'class="lit"') if calm else drawn)
    for name, b in layout["boxes"].items():
        body.append(draw_box(b, name not in lit))
    seen = {}
    for number, place in enumerate(places, 1):
        k = seen[place] = seen.get(place, -1) + 1
        if place in layout["boxes"]:
            b = layout["boxes"][place]
            # several numbers on one box read from left to right and end at its corner
            x, y, dx = b["x"] + b["w"] - 14 - 29 * (places.count(place) - 1), b["y"], 29
        else:
            x, y, dx = layout["arrows"][place]["badge"]
            if dx < 0:  # several numbers on one arrow read from left to right too
                x, dx = x + dx * (places.count(place) - 1), -dx
        body.append(badge(x + k * dx, y, number))
    return svg(slug, layout["size"], title, desc, body)


# slug, title, what the picture shows, lit boxes, the place of each step, lit arrows beyond those. The steps are those of the
# page that shows the picture, in docs/how-it-works/, and of the same case in docs/architecture.md.
EVERY = "caller service cdriver ldriver store"
SITE_CASES = [
    ("front", "May this customer do one more?",
     "Your program asks quota-service, which checks the caller, reads the customer's limit and adds one to the count "
     "in your database, if the limit allows it. It answers yes or no.",
     EVERY, "ask service lstore cstore", ""),
    ("overview", "The normal way",
     "Your program asks its own quota-service before the work, which counts in your database through a driver, and "
     "does the work only after a yes.",
     EVERY, "ask caller", "answer ccall cstore lcall lstore"),
    ("one-more", "May this customer do one more?",
     "Your program asks quota-service, which checks the caller, reads the customer's limit and adds one to the counter.",
     EVERY, "ask service lstore cstore caller", "answer ccall lcall"),
    ("limit-reached", "The limit is reached",
     "The database refuses the add at the limit, quota-service answers exhausted, and your program refuses the customer.",
     EVERY, "ask store answer caller", "ccall cstore lcall lstore"),
    ("store-down", "The database does not answer",
     "The database does not answer quota-service, and the fail mode of the meter in the Plan decides the answer to your "
     "program.",
     "caller service cdriver store", "ask store answer answer", "ccall cstore"),
    ("service-down", "quota-service does not answer",
     "Your program gets no answer from quota-service, repeats once, then does what it has written down: refuse or let pass.",
     "caller service", "ask ask caller caller", ""),
]


def main():
    for slug, title, desc, lit, places, more in SITE_CASES:
        for name, tall in ((slug, False), (f"{slug}-upright", True)):
            drawn = picture(name, plain(tall), title, desc, lit, places, more, calm=slug == "front")
            (OUT / f"{name}.svg").write_text(drawn, encoding="utf-8", newline="\n")
    for slug, layout, title, desc, lit, places, more in CASES:
        (OUT / f"{slug}.svg").write_text(picture(slug, layout, title, desc, lit, places, more), encoding="utf-8", newline="\n")


if __name__ == "__main__":
    main()
