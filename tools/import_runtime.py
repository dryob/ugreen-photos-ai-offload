#!/usr/bin/env python3
"""Import a per-file allowlist from an administrator's read-only runtime export."""

import argparse
import os
import shutil
import stat
import tempfile
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import BinaryIO

from worker_selection import DEFAULT_WORKER, WORKERS, add_worker_option

DIRECTORY = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW


def components(value: str) -> list[str]:
    parts = value.split("/")
    if any(p in {"", ".", ".."} for p in parts) or any(ord(c) < 32 for c in value):
        raise ValueError("expected a clean relative file path")
    return parts


def read_allowlist(
    path: Path, worker: str = DEFAULT_WORKER
) -> list[tuple[list[str], str]]:
    executable = f"sbin/{WORKERS[worker]}"
    entries = {}
    for number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        try:
            source, destination = line.split("\t")
            parts = components(destination)
            if destination != executable and not (
                len(parts) > 1 and parts[0] in {"libs", "workspace"}
            ):
                raise ValueError("destination must be the worker, libs/, or workspace/")
            if destination in entries:
                raise ValueError("duplicate destination")
            entries[destination] = components(source)
        except ValueError as exc:
            raise ValueError(f"allowlist line {number}: {exc}") from exc
    if executable not in entries or not any(p.startswith("workspace/") for p in entries):
        raise ValueError(
            "allowlist must include the stock worker and its workspace files"
        )
    return [(source, destination) for destination, source in entries.items()]


@contextmanager
def open_source(root_fd: int, parts: list[str]) -> Iterator[BinaryIO]:
    directory = os.dup(root_fd)
    try:
        for part in parts[:-1]:
            next_fd = os.open(part, DIRECTORY, dir_fd=directory)
            os.close(directory)
            directory = next_fd
        fd = os.open(
            parts[-1], os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=directory
        )
        with os.fdopen(fd, "rb") as stream:
            if not stat.S_ISREG(os.fstat(stream.fileno()).st_mode):
                raise ValueError("allowlisted source is not a regular file")
            yield stream
    finally:
        os.close(directory)


def import_runtime(
    source: Path, allowlist: Path, output: Path, worker: str = DEFAULT_WORKER
) -> int:
    entries = read_allowlist(allowlist, worker)
    executable = f"sbin/{WORKERS[worker]}"
    source = source.resolve(strict=True)
    output = output.parent.resolve(strict=True) / output.name
    if output.is_relative_to(source):
        raise ValueError("put the imported copy outside the source export")
    checkout = Path(__file__).resolve().parents[1]
    if output.is_relative_to(checkout):
        raise ValueError("put the imported copy outside the project directory")
    if output.exists() or output.is_symlink():
        raise FileExistsError("output directory already exists")
    root_fd = os.open(source, DIRECTORY)
    try:
        with tempfile.TemporaryDirectory(
            prefix=".runtime-import-", dir=output.parent
        ) as temp:
            stage = Path(temp) / "runtime"
            stage.mkdir(mode=0o700)
            for index, (parts, destination) in enumerate(entries, 1):
                target = stage / destination
                target.parent.mkdir(parents=True, exist_ok=True)
                try:
                    with (
                        open_source(root_fd, parts) as stream,
                        target.open("xb") as copy,
                    ):
                        shutil.copyfileobj(stream, copy)
                    target.chmod(0o700 if destination == executable else 0o600)
                except OSError as exc:
                    raise OSError(
                        f"cannot copy allowlist entry {index}: {exc.strerror}"
                    ) from exc
            # mkdir claims a new destination without replacing an existing directory.
            output.mkdir(mode=0o700)
            try:
                stage.rename(output)
            except OSError:
                output.rmdir()
                raise
    finally:
        os.close(root_fd)
    return len(entries)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    add_worker_option(parser)
    parser.add_argument(
        "--source", required=True, type=Path, help="mounted NAS export or local copy"
    )
    parser.add_argument(
        "--allowlist",
        required=True,
        type=Path,
        help="tab-separated source and destination paths",
    )
    parser.add_argument(
        "--output",
        required=True,
        type=Path,
        help="new directory outside the source and checkout",
    )
    args = parser.parse_args()
    try:
        count = import_runtime(args.source, args.allowlist, args.output, args.worker)
    except (OSError, ValueError) as exc:
        parser.exit(1, f"import-runtime: {exc}\n")
    print(f"Imported {count} files into a private runtime copy.")


if __name__ == "__main__":
    main()
