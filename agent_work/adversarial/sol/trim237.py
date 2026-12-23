#!/usr/bin/env python3
"""Trim display padding from explicitly named, completed campaign text logs."""
import pathlib,sys
base=(pathlib.Path(__file__).resolve().parent/'evidence/237').resolve()
for arg in sys.argv[1:]:
 p=pathlib.Path(arg).resolve()
 assert p.is_relative_to(base) and p.suffix=='.log',p
 text=p.read_text();p.write_text('\n'.join(line.rstrip() for line in text.splitlines())+'\n')
