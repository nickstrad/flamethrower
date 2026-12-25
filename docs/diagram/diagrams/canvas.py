"""canvas.py: a character grid for the hand-placed text drawings in docs/diagram/.

Each drawing script beside this file (context.py, containers.py, ...) places boxes and
arrows by column and row and prints the result; agent_work/scripts/check-diagrams.py
checks that the text block under each <!-- c4-text: diagrams/NAME.py --> marker is
exactly that output, and rewrites it with --update. Coordinates: x is the column, y the
row, both from 0. A box of n lines is n+2 rows tall. Junctions where an arrow leaves a box
(┬ ┴ ├ ┤), arrowheads (▲ ▼ ◀ ▶) and crossings of a boundary (╪) are put by hand.
"""


class Canvas:
    def __init__(self, width, height):
        self.width, self.height = width, height
        self.grid = [[" "] * width for _ in range(height)]

    def put(self, x, y, ch):
        self.grid[y][x] = ch

    def text(self, x, y, s):
        for i, ch in enumerate(s):
            self.grid[y][x + i] = ch

    def box(self, x, y, w, lines, double=False):
        """A box w columns wide whose top-left corner is (x, y); lines are its text."""
        h = len(lines) + 2
        H, V, tl, tr, bl, br = ("═", "║", "╔", "╗", "╚", "╝") if double else ("─", "│", "┌", "┐", "└", "┘")
        self.put(x, y, tl)
        self.put(x + w - 1, y, tr)
        self.put(x, y + h - 1, bl)
        self.put(x + w - 1, y + h - 1, br)
        for i in range(1, w - 1):
            self.put(x + i, y, H)
            self.put(x + i, y + h - 1, H)
        for j in range(1, h - 1):
            self.put(x, y + j, V)
            self.put(x + w - 1, y + j, V)
        for j, line in enumerate(lines):
            if len(line) > w - 4:
                raise ValueError(f"box at ({x},{y}): {line!r} is wider than {w - 4} columns")
            self.text(x + 2, y + 1 + j, line)

    def h(self, x1, x2, y, ch="─"):
        for x in range(min(x1, x2), max(x1, x2) + 1):
            self.put(x, y, ch)

    def v(self, x, y1, y2, ch="│"):
        for y in range(min(y1, y2), max(y1, y2) + 1):
            self.put(x, y, ch)

    def up(self, x, y_from, y_head, label=None, lx=None, ly=None, cross=None):
        """An arrow leaving a box's top edge at (x, y_from) with its head at y_head."""
        self.put(x, y_from, "┴")
        self.v(x, y_head + 1, y_from - 1)
        self.put(x, y_head, "▲")
        if cross is not None:
            self.put(x, cross, "╪")
        if label:
            self.text(x + 1 if lx is None else lx, ly, label)

    def down(self, x, y_from, y_head, label=None, lx=None, ly=None, cross=None):
        """An arrow leaving a box's bottom edge at (x, y_from) with its head at y_head."""
        self.put(x, y_from, "┬")
        self.v(x, y_from + 1, y_head - 1)
        self.put(x, y_head, "▼")
        if cross is not None:
            self.put(x, cross, "╪")
        if label:
            self.text(x + 1 if lx is None else lx, ly, label)

    def render(self):
        rows = ["".join(r).rstrip() for r in self.grid]
        while rows and not rows[-1]:
            rows.pop()
        return "\n".join(rows)
