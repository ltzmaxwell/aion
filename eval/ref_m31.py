#!/usr/bin/env python3
"""Reference checks for M31 gates (switch, generic Map[K,V], closures & scoped func)."""
import sys


def switch_generic_map():
    print("sw_int=low|mid|hi|other")
    print("sw_str=add|call|unknown")
    print("sw_tagless=neg|zero|pos")
    print("map_ref=alice:100,bob:250 count=2")
    print("map_i64=10:blk10,20:blk20,30:blk30 del20=0")
    print("map_struct=tx1:42:ok")


def closures_scoped():
    print("adder=15|42")
    print("greeting=hello, aion!")
    print("fn_ref=20|60")
    print("scoped_sum=150 count=5")
    print("chained_sum=60")


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    fn = {
        "switch_generic_map": switch_generic_map,
        "closures_scoped": closures_scoped,
    }.get(cmd)
    if not fn:
        raise SystemExit(f"unknown command: {cmd}")
    fn()
