#!/usr/bin/env python3
"""Start an authorized stock worker without modifying it or its workspace."""

import argparse
import os
from pathlib import Path

from worker_selection import WORKERS, add_worker_option


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    add_worker_option(parser)
    parser.add_argument(
        "runtime", type=Path, help="private runtime returned by the importer"
    )
    parser.add_argument(
        "--library-dir",
        type=Path,
        action="append",
        default=[],
        help="additional compatible runtime directory; repeatable",
    )
    args = parser.parse_args()
    root = args.runtime.resolve(strict=True)
    exe = root / "sbin" / WORKERS[args.worker]
    library_dirs = [root / "libs", *(p.resolve(strict=True) for p in args.library_dir)]
    env = os.environ.copy()
    env.pop("LD_PRELOAD", None)
    env.pop("LD_AUDIT", None)
    env["LD_LIBRARY_PATH"] = os.pathsep.join(map(str, library_dirs))
    os.chdir(exe.parent)
    os.execve(exe, [str(exe)], env)


if __name__ == "__main__":
    main()
