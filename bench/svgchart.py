"""Small SVG line charts for the benchmark plots, standard library only.

A figure is a grid of panels (small multiples) under one title. Each
panel has one y-axis; two measures with different units go in two panels,
never on two axes of one panel.

Series keep their colour across every panel of a figure: the caller gives
each entity (a policy, a run) a fixed palette slot. Colour is never the
only cue: each slot also has its own marker shape (charts with markers) or
dash pattern (timelines without markers), and the legend shows both.

The SVG carries its own light and dark colours and follows the viewer's
system setting (prefers-color-scheme), so it reads in both GitHub themes.
Each data point has a <title>, shown as a tooltip when the SVG is opened
on its own.
"""

import math
from dataclasses import dataclass, field
from html import escape

# Palette: the first five slots of a categorical palette checked for
# colour-blind separation on white and on #191919 (adjacent pairs, CVD
# delta E >= 11). Four light-mode colours are below 3:1 contrast on white,
# so every figure has the numbers in a table too (bench/README.md, CSVs).
SLOTS_LIGHT = ["#257de0", "#f47230", "#00b894", "#f2a600", "#ee7fac"]
SLOTS_DARK = ["#338ced", "#e76624", "#00a888", "#d28e05", "#e24d8b"]
MARKERS = ["circle", "square", "triangle", "diamond", "triangle-down"]
DASHES = ["", "7 4", "2 3", "9 3 2 3", "14 5"]

LIGHT = {"surface": "#ffffff", "ink": "#191919", "ink2": "#666666",
         "grid": "#e7e7e7", "axis": "#c2c2c2", "band": "#f2f2f2"}
DARK = {"surface": "#191919", "ink": "#efefef", "ink2": "#9c9c9c",
        "grid": "#303030", "axis": "#474747", "band": "#262626"}

FONT = "system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif"

# Layout, in px.
PANEL_W, PANEL_H = 310, 230  # default panel size
PLOT_LEFT, PLOT_RIGHT, PLOT_TOP, PLOT_BOTTOM = 58, 14, 40, 42
END_LABELS_W = 190  # extra right margin for labels at the lines' ends
GAP = 16  # between panels


@dataclass
class Series:
    name: str
    slot: int  # palette slot, fixed per entity across a figure
    points: list  # (x, y); y may be None for a gap
    step: bool = False  # sampled state: hold each value until the next point


@dataclass
class Panel:
    title: str  # include the unit, e.g. "TTFT p99 (ms, log scale)"
    series: list
    x_label: str
    y_log: bool = False
    y_from_zero: bool = True  # linear axes only
    y_max: float = None
    y_fmt: object = None  # tick label function; default: thousands separators
    x_fmt: object = None
    markers: bool = True  # False for dense timelines: lines only
    vlines: list = field(default_factory=list)  # (x, label)
    bands: list = field(default_factory=list)  # (x0, x1, label)
    point_fmt: object = None  # (series, x, y) -> tooltip text
    end_labels: bool = False  # name each line at its last point


def number(v):
    if v == 0:
        return "0"
    if abs(v) >= 1:
        return f"{v:,.0f}" if v == round(v) else f"{v:,.1f}"
    return f"{v:g}"


def nice_step(span, target=5):
    """A 1, 2 or 5 x 10^k step giving about `target` ticks over span."""
    raw = span / target
    mag = 10 ** math.floor(math.log10(raw))
    for m in (1, 2, 5, 10):
        if m * mag >= raw:
            return m * mag
    return 10 * mag


def linear_ticks(lo, hi, from_zero, fixed_max=None):
    if from_zero:
        lo = min(lo, 0)
    if fixed_max is not None:
        hi = fixed_max
    if hi == lo:
        hi = lo + 1
    step = nice_step(hi - lo)
    lo = math.floor(lo / step) * step
    hi = math.ceil(hi / step - 1e-9) * step
    n = round((hi - lo) / step)
    return lo, hi, [lo + i * step for i in range(n + 1)]


def log_ticks(lo, hi):
    """Ticks at 1, 2, 5 x 10^k, with the domain snapped out to ticks."""
    cands = [m * 10 ** k for k in range(-3, 7) for m in (1, 2, 5)]
    lo = max(c for c in cands if c <= lo)
    hi = min(c for c in cands if c >= hi)
    ticks = [c for c in cands if lo <= c <= hi]
    if len(ticks) > 8:  # too dense: keep powers of ten and the ends
        ticks = [t for t in ticks if t in (lo, hi) or math.log10(t) == round(math.log10(t))]
    return lo, hi, ticks


def marker(shape, x, y, r=4.5):
    if shape == "circle":
        return f'<circle cx="{x:.1f}" cy="{y:.1f}" r="{r}"/>'
    if shape == "square":
        s = r * 0.9
        return f'<rect x="{x - s:.1f}" y="{y - s:.1f}" width="{2 * s:.1f}" height="{2 * s:.1f}" rx="1"/>'
    if shape == "diamond":
        s = r * 1.25
        pts = [(x, y - s), (x + s, y), (x, y + s), (x - s, y)]
    elif shape == "triangle":
        s = r * 1.2
        pts = [(x, y - s), (x + s, y + s * 0.8), (x - s, y + s * 0.8)]
    else:  # triangle-down
        s = r * 1.2
        pts = [(x, y + s), (x + s, y - s * 0.8), (x - s, y - s * 0.8)]
    return '<polygon points="' + " ".join(f"{a:.1f},{b:.1f}" for a, b in pts) + '"/>'


def text_width(s, size=12):
    return len(s) * size * 0.56  # rough, for laying out legends


def spread(ys, gap, lo, hi):
    """Moves sorted label positions apart so they're at least gap apart,
    staying within [lo, hi]."""
    out = []
    for y in ys:
        out.append(max(y, out[-1] + gap) if out else max(y, lo))
    for i in range(len(out) - 1, -1, -1):  # push back up from the bottom
        limit = hi if i == len(out) - 1 else out[i + 1] - gap
        out[i] = min(out[i], limit)
    return out


def draw_panel(p, ox, oy, w, h, uid):
    """SVG for panel p, w x h px, with its top-left corner at (ox, oy)."""
    right = PLOT_RIGHT + (END_LABELS_W if p.end_labels else 0)
    x0, x1 = ox + PLOT_LEFT, ox + w - right
    y0, y1 = oy + PLOT_TOP, oy + h - PLOT_BOTTOM  # y0 is the top

    xs = [x for s in p.series for x, _ in s.points]
    ys = [y for s in p.series for _, y in s.points if y is not None]
    for x, _ in p.vlines:
        xs.append(x)
    for a, b, _ in p.bands:
        xs += [a, b]
    xlo, xhi, xticks = linear_ticks(min(xs), max(xs), from_zero=False)
    if p.y_log:
        ylo, yhi, yticks = log_ticks(min(ys), max(ys))
        yscale = lambda v: y1 - (math.log10(v) - math.log10(ylo)) / (math.log10(yhi) - math.log10(ylo)) * (y1 - y0)
    else:
        ylo, yhi, yticks = linear_ticks(min(ys), max(ys), p.y_from_zero, p.y_max)
        yscale = lambda v: y1 - (v - ylo) / (yhi - ylo) * (y1 - y0)
    xscale = lambda v: x0 + (v - xlo) / (xhi - xlo) * (x1 - x0)
    yfmt = p.y_fmt or number
    xfmt = p.x_fmt or number

    out = [f'<text class="title" x="{ox + 4}" y="{oy + 16}">{escape(p.title)}</text>']
    for a, b, label in p.bands:
        out.append(f'<rect class="band" x="{xscale(a):.1f}" y="{y0}" width="{xscale(b) - xscale(a):.1f}" height="{y1 - y0}"/>')
        out.append(f'<text class="note" x="{(xscale(a) + xscale(b)) / 2:.1f}" y="{y0 - 5}" text-anchor="middle">{escape(label)}</text>')
    for t in yticks:
        y = yscale(t)
        out.append(f'<line class="grid" x1="{x0}" x2="{x1}" y1="{y:.1f}" y2="{y:.1f}"/>')
        out.append(f'<text class="tick" x="{x0 - 6}" y="{y + 4:.1f}" text-anchor="end">{escape(yfmt(t))}</text>')
    for t in xticks:
        out.append(f'<text class="tick" x="{xscale(t):.1f}" y="{y1 + 16}" text-anchor="middle">{escape(xfmt(t))}</text>')
    out.append(f'<line class="axis" x1="{x0}" x2="{x1}" y1="{y1}" y2="{y1}"/>')
    out.append(f'<text class="tick" x="{(x0 + x1) / 2:.1f}" y="{y1 + 34}" text-anchor="middle">{escape(p.x_label)}</text>')
    for x, label in p.vlines:
        X = xscale(x)
        out.append(f'<line class="vline" x1="{X:.1f}" x2="{X:.1f}" y1="{y0}" y2="{y1}"/>')
        out.append(f'<text class="note" x="{X:.1f}" y="{y0 - 5}" text-anchor="middle">{escape(label)}</text>')

    # Lines, clipped to the plot area; then points on top.
    clip = f"clip{uid}"
    out.append(f'<clipPath id="{clip}"><rect x="{x0}" y="{y0 - 6}" width="{x1 - x0}" height="{y1 - y0 + 6}"/></clipPath>')
    for s in p.series:
        path, pen_down, prev_y = [], False, None
        for x, y in s.points:
            if y is None:
                pen_down = False
                continue
            X, Y = xscale(x), yscale(y)
            if not pen_down:
                path.append(f"M{X:.1f},{Y:.1f}")
            elif s.step:
                path.append(f"H{X:.1f}V{Y:.1f}")
            else:
                path.append(f"L{X:.1f},{Y:.1f}")
            pen_down, prev_y = True, Y
        dash = DASHES[s.slot] if dashed(p) else ""
        dash_attr = f' stroke-dasharray="{dash}"' if dash else ""
        out.append(f'<path class="line s{s.slot}" d="{"".join(path)}"{dash_attr} clip-path="url(#{clip})"/>')
    for s in p.series:
        out.append(f'<g class="{"mark" if p.markers else "hit"} s{s.slot}">')
        for x, y in s.points:
            if y is None:
                continue
            X, Y = xscale(x), yscale(y)
            tip = p.point_fmt(s, x, y) if p.point_fmt else f"{s.name}: {xfmt(x)}, {yfmt(y)}"
            shape = marker(MARKERS[s.slot], X, Y) if p.markers else f'<circle cx="{X:.1f}" cy="{Y:.1f}" r="5"/>'
            out.append(shape.replace("/>", f"><title>{escape(tip)}</title></{shape[1:shape.index(' ')]}>"))
        out.append("</g>")

    if p.end_labels:
        ends = sorted((yscale(pts[-1][1]), s.name) for s in p.series
                      if (pts := [pt for pt in s.points if pt[1] is not None]))
        for Y, (_, name) in zip(spread([e[0] for e in ends], 15, y0, y1), ends):
            out.append(f'<text class="legend" x="{x1 + 10}" y="{Y + 4:.1f}">{escape(name)}</text>')
    return out


def dashed(p):
    """Whether panel p tells its lines apart by dash pattern: lines without
    markers, and more than one of them."""
    return not p.markers and len(p.series) > 1


def legend(entries, x, y, width, markers):
    """One row (wrapping if needed) of swatch + name for each (name, slot,
    dashed)."""
    out, cx = [], x
    for name, slot, is_dashed in entries:
        w = 30 + text_width(name) + 18
        if cx + w > x + width and cx > x:
            cx, y = x, y + 20
        dash = DASHES[slot] if is_dashed else ""
        dash_attr = f' stroke-dasharray="{dash}"' if dash else ""
        out.append(f'<path class="line s{slot}" d="M{cx:.1f},{y:.1f}h24"{dash_attr}/>')
        if markers:
            out.append(f'<g class="mark s{slot}">{marker(MARKERS[slot], cx + 12, y)}</g>')
        out.append(f'<text class="legend" x="{cx + 30:.1f}" y="{y + 4:.1f}">{escape(name)}</text>')
        cx += w
    return out, y


def style():
    def block(c, slots):
        v = ";".join(f"--{k}:{val}" for k, val in c.items())
        v += ";" + ";".join(f"--s{i}:{col}" for i, col in enumerate(slots))
        return v
    rules = [
        f"svg{{{block(LIGHT, SLOTS_LIGHT)}}}",
        f"@media (prefers-color-scheme: dark){{svg{{{block(DARK, SLOTS_DARK)}}}}}",
        "text{font-family:" + FONT + ";fill:var(--ink2);font-size:12px}",
        ".bg{fill:var(--surface)}",
        ".h1{fill:var(--ink);font-size:16px;font-weight:600}",
        ".title{fill:var(--ink);font-size:13px;font-weight:600}",
        ".legend{fill:var(--ink)}",
        ".note{font-size:11px}",
        ".grid{stroke:var(--grid);stroke-width:1}",
        ".axis{stroke:var(--axis);stroke-width:1}",
        ".vline{stroke:var(--ink2);stroke-width:1;stroke-dasharray:3 3}",
        ".band{fill:var(--band)}",
        ".line{fill:none;stroke-width:2;stroke-linejoin:round;stroke-linecap:round}",
        ".mark{stroke:var(--surface);stroke-width:2}",
        ".hit{fill:transparent;stroke:none}",
    ]
    for i in range(len(SLOTS_LIGHT)):
        rules.append(f".line.s{i}{{stroke:var(--s{i})}} .mark.s{i}{{fill:var(--s{i})}}")
    return "\n".join(rules)


def figure(title, subtitle, panels, cols, notes=(), panel_size=(PANEL_W, PANEL_H)):
    """The whole SVG document: title, subtitle, a legend of every series
    (in slot order), the panels in a grid of `cols` columns, then notes."""
    pw, ph = panel_size
    rows = math.ceil(len(panels) / cols)
    width = cols * pw + (cols - 1) * GAP + 2 * GAP
    seen = {}
    for p in panels:
        for s in p.series:
            seen.setdefault(s.slot, (s.name, s.slot, dashed(p)))
    entries = [seen[slot] for slot in sorted(seen)]
    markers = all(p.markers for p in panels)
    leg, leg_y = legend(entries, GAP, 70, width - 2 * GAP, markers)
    top = leg_y + 18
    height = top + rows * ph + (rows - 1) * GAP + 14 + 16 * len(notes)

    out = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {width:.0f} {height:.0f}" '
        f'width="{width:.0f}" height="{height:.0f}" role="img" aria-labelledby="t d">',
        f'<title id="t">{escape(title)}</title><desc id="d">{escape(subtitle)}</desc>',
        f"<style>\n{style()}\n</style>",
        f'<rect class="bg" width="{width:.0f}" height="{height:.0f}" rx="6"/>',
        f'<text class="h1" x="{GAP}" y="28">{escape(title)}</text>',
        f'<text x="{GAP}" y="48">{escape(subtitle)}</text>',
    ]
    out += leg
    for i, p in enumerate(panels):
        r, c = divmod(i, cols)
        out += draw_panel(p, GAP + c * (pw + GAP), top + r * (ph + GAP), pw, ph, i)
    ny = top + rows * ph + (rows - 1) * GAP + 14
    for n in notes:
        out.append(f'<text class="note" x="{GAP}" y="{ny:.0f}">{escape(n)}</text>')
        ny += 16
    out.append("</svg>")
    return "\n".join(out) + "\n"
