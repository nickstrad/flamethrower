#!/usr/bin/env python3
"""model-margins.py LOG... — tabulate the "MODEL MARGINS <test>: <n> <event>; ..." lines
of many independently seeded runs (model-margins.sh writes them): for each test and each
required event, how many runs reached it, the minimum, median and mean per-run count, and
the estimated chance that one run misses it. The estimate is the larger of a Poisson zero
(exp(-mean)) and a negative-binomial zero fitted to the mean and variance (the counts are
overdispersed: a case either drives the region several times or not at all). An event is
THIN when a run missed it or the estimate is above 1 in 1000.
"""
import math
import re
import statistics
import sys

LINE = re.compile(r"^MODEL MARGINS (\S+): (.*)$")


def p_miss(counts):
    m = statistics.fmean(counts)
    if m == 0:
        return 1.0
    pois = math.exp(-m)
    v = statistics.pvariance(counts) if len(counts) > 1 else m
    if v > m:
        r = m * m / (v - m)
        nb = (m / v) ** r
    else:
        nb = pois
    return max(pois, nb)


def main(paths):
    per = {}  # test -> event -> [counts]
    runs = {}
    for p in paths:
        with open(p, errors="replace") as f:
            for line in f:
                mm = LINE.match(line.rstrip("\n"))
                if not mm:
                    continue
                test = mm.group(1)
                runs[test] = runs.get(test, 0) + 1
                for part in mm.group(2).split("; "):
                    n, ev = part.split(" ", 1)
                    per.setdefault(test, {}).setdefault(ev, []).append(int(n))
    for test in sorted(per):
        n = runs[test]
        print(f"## {test}: {n} runs")
        print(f"{'reached':>8} {'min':>4} {'median':>6} {'mean':>7} {'P(miss)':>9}  event")
        rows = []
        for ev, c in per[test].items():
            c = c + [0] * (n - len(c))
            rows.append((p_miss(c), ev, c))
        rows.sort(key=lambda r: (-r[0], r[1]))
        thin = 0
        for pm, ev, c in rows:
            reached = sum(1 for x in c if x > 0)
            flag = "  THIN" if reached < n or pm > 1e-3 else ""
            thin += bool(flag)
            print(f"{reached:>4}/{n:<3} {min(c):>4} {statistics.median(c):>6g} {statistics.fmean(c):>7.1f} {pm:>9.1e}  {ev}{flag}")
        print(f"thin: {thin}\n")


if __name__ == "__main__":
    main(sys.argv[1:])
