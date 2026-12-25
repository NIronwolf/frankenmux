#!/usr/bin/env python3
"""Run the #89 visible-window lifecycle stress and alternating timing trials."""

import argparse
import os
from pathlib import Path
import re
import subprocess


def machine():
    load = Path("/proc/loadavg").read_text().strip()
    try:
        gpu = subprocess.run(
            ["nvidia-smi", "--query-gpu=name,memory.free,utilization.gpu",
             "--format=csv,noheader"], capture_output=True, text=True, timeout=5,
            check=True,
        ).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        gpu = "GPU load unavailable"
    return f"loadavg={load}\ngpu={gpu}\n"


def run(args, name, binary, stress):
    env = {k: v for k, v in os.environ.items() if not k.startswith("FRANKENMUX_IMGUI_")}
    env.update(XDG_SESSION_TYPE="x11", WAYLAND_DISPLAY="wayland-frankenmux-unavailable",
               FRANKENMUX_IMGUI_PLATFORM="x11", FRANKENMUX_IMGUI_MODE="viewports",
               FRANKENMUX_IMGUI_DETACH="1", FRANKENMUX_IMGUI_ANIMATE="1",
               FRANKENMUX_CACHE_DIR=str(args.logs / "cache"))
    if stress:
        env["FRANKENMUX_IMGUI_STRESS"] = "1"
    cmd = [binary, "--auto-exit", str(args.seconds), "--profile", "--vsync", "off",
           "--width", "900", "--height", "600", "--config-dir", str(args.logs),
           args.fixture, args.fixture]
    log = args.logs / f"{name}.log"
    with log.open("w") as out:
        out.write("Before\n" + machine())
        out.flush()
        try:
            result = subprocess.run(cmd, env=env, stdout=out, stderr=subprocess.STDOUT,
                                    timeout=args.seconds + 25, check=False)
            status = f"exit={result.returncode}"
            passed = result.returncode == 0
        except subprocess.TimeoutExpired:
            status = "timeout"
            passed = False
        out.write("After\n" + machine() + status + "\n")
    report = log.read_text(errors="replace")
    lifecycle = re.search(r"created=(\d+) destroyed=(\d+) failed=(\d+) input_dropped=(\d+)", report)
    counts = tuple(map(int, lifecycle.groups())) if lifecycle else (0, 0, -1, -1)
    swapped = re.search(r"imgui secondary: swaps=[1-9]", report) is not None
    if stress:
        played = re.search(r"^profile loops=.*PTS_A=([\d.]+) PTS_B=([\d.]+)", report, re.M)
        passed &= (counts[0] >= 10 and counts[0] == counts[1] and counts[2:] == (0, 0)
                   and played is not None and min(map(float, played.groups())) >= args.seconds - 1
                   and swapped)
    elif name.startswith("after-"):
        passed &= counts == (1, 1, 0, 0) and swapped
    elif name.startswith("before-"):
        passed &= re.search(r"^imgui: panel=Queue .*main=false .*viewports=2 ", report, re.M) is not None
    print(f"{name} {'pass' if passed else 'failed'} {status}", flush=True)
    return passed


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("before", help="tagged executable from the base revision")
    parser.add_argument("after", help="tagged executable with the queued backend")
    parser.add_argument("fixture", help="synthetic video, at least --seconds long")
    parser.add_argument("logs", type=Path)
    parser.add_argument("--no-imgui", help="optional executable without the imgui tag")
    parser.add_argument("--seconds", type=int, default=8)
    parser.add_argument("--repeats", type=int, default=3)
    args = parser.parse_args()
    args.logs.mkdir(parents=True, exist_ok=True)
    passed = True
    for i in range(1, args.repeats + 1):
        builds = [("before", args.before), ("after", args.after)]
        if i % 2 == 0:
            builds.reverse()
        if args.no_imgui:
            builds.insert(0, ("no-imgui", args.no_imgui))
        for name, binary in builds:
            passed &= run(args, f"{name}-{i}", binary, stress=False)
        passed &= run(args, f"stress-{i}", args.after, stress=True)
    raise SystemExit(0 if passed else 1)


if __name__ == "__main__":
    main()
