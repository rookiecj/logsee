#!/usr/bin/env python3
"""Measure the shipped Logsee CLI with a real stdin pipe and controlling PTY."""

import argparse
from collections import deque
import errno
import fcntl
import json
import math
import os
from pathlib import Path
import pty
import re
import select
import signal
import struct
import tempfile
import termios
import time

ANSI = re.compile(rb"\x1b\[[0-?]*[ -/]*[@-~]")
STATUS = re.compile(rb"lines:(\d+)/(\d+|\?)[^\r\n]*?follow:(on|off)")
TERMINAL_REPLIES = {
    b"\x1b]11;?": b"\x1b]11;rgb:0000/0000/0000\x1b\\",
    b"\x1b]10;?": b"\x1b]10;rgb:ffff/ffff/ffff\x1b\\",
    b"\x1b[6n": b"\x1b[1;1R",
}
LINE = (
    b"#000000 time_ns=1234567890123 layer=vhal event=notify.property.returned "
    b"status=0 reason=0 cookie=0 batch=0 span=0 parent=0 origin=0 aux=1 "
    b"prop=0x2160100c area=0x0 client_id=4\n"
)


def summary(samples):
    if not samples:
        return {"samples": 0}
    values = sorted(samples)
    return {
        "samples": len(values),
        **{name: round(values[math.ceil(len(values) * q) - 1], 2)
           for name, q in (("p50", .5), ("p95", .95), ("max", 1))},
    }


class Terminal:
    def __init__(self, binary, output, home, rows, cols):
        reader, self.writer = os.pipe()
        size = struct.pack("HHHH", rows, cols, 0, 0)
        self.pid, self.master = pty.fork()
        if self.pid == 0:
            try:
                fcntl.ioctl(1, termios.TIOCSWINSZ, size)
                os.dup2(reader, 0)
                os.close(reader)
                os.close(self.writer)
                env = dict(os.environ, TERM="xterm-256color", HOME=str(home),
                           XDG_CONFIG_HOME=str(home))
                os.execve(binary, [binary, "--out", str(output), "-"], env)
            finally:
                os._exit(127)
        os.close(reader)
        os.set_blocking(self.writer, False)
        self.last_output = b""
        self.status = None

    def pump(self):
        try:
            data = os.read(self.master, 65536)
        except OSError as error:
            if error.errno == errno.EIO:
                raise RuntimeError("Logsee exited before the measurement finished") from error
            raise
        for query, reply in TERMINAL_REPLIES.items():
            if query in data:
                self.key(reply)
        # A terminal write can be split across PTY reads.
        output = self.last_output + data
        clean = ANSI.sub(b"", output)
        frames = list(STATUS.finditer(clean))
        if frames:
            cursor, total, follow = frames[-1].groups()
            self.status = (int(cursor), None if total == b"?" else int(total), follow == b"on")
        self.last_output = output[-512:]
        return clean

    def key(self, key):
        os.write(self.master, key)

    def wait_status(self, predicate, timeout=15):
        start = time.monotonic()
        if self.status is not None and predicate(*self.status):
            return 0.0
        while time.monotonic() - start < timeout:
            if select.select([self.master], [], [], .02)[0]:
                self.pump()
                if self.status is not None and predicate(*self.status):
                    return (time.monotonic() - start) * 1000
        raise RuntimeError(f"Timed out waiting for a terminal frame, last status {self.status}")

    def close(self):
        os.close(self.master)
        os.close(self.writer)
        if self.pid is None:
            return
        try:
            os.kill(self.pid, signal.SIGKILL)
            os.waitpid(self.pid, 0)
        except ProcessLookupError:
            pass


class EditorProbe:
    """Measure single trigger keys, typing after focus, and coalesced reads."""

    def __init__(self, start, filter_text):
        self.next_key = start + .5
        self.filter_text = filter_text.encode()
        self.started = 0
        self.active = None
        self.samples = {}
        self.attempts = {}

    def send(self, term, phase, label, keys, now):
        name = label.decode().split()[0].lower() + "_" + phase
        self.attempts[name] = self.attempts.get(name, 0) + 1
        self.active = (phase, label, name, now)
        term.key(keys)

    def tick(self, term, now):
        if self.active and now - self.active[3] >= .4:
            self.finish(term, now)
        if self.active or now < self.next_key:
            return
        trigger, label = ((b":", b"FILTER INPUT"), (b"/", b"SEARCH INPUT"))[self.started % 2]
        burst = self.started % 4 >= 2
        self.started += 1
        if burst:
            self.send(term, "burst", label, trigger + b"notify", now)
        else:
            self.send(term, "trigger", label, trigger, now)

    def observe(self, term, clean, now):
        if self.active is None:
            return
        phase, label, name, began = self.active
        prefix = self.filter_text if label == b"FILTER INPUT" else b""
        typed = b"" if phase == "trigger" else b"notify"
        expected = b"> " + prefix + typed + b"_"
        if not re.search(label + rb"[^\r\n]*" + re.escape(expected), clean):
            return
        self.samples.setdefault(name, []).append((now - began) * 1000)
        if phase == "trigger":
            self.send(term, "typing", label, b"notify", time.monotonic())
        else:
            self.finish(term, now)

    def finish(self, term, now):
        term.key(b"\x1b")
        self.active = None
        self.next_key = now + .35

    def result(self):
        return {
            name: {"attempts": count, **summary(self.samples.get(name, []))}
            for name, count in sorted(self.attempts.items())
        }


def preload(output, lines):
    with output.open("wb") as file:
        blocks, tail = divmod(lines, 4096)
        block = LINE * 4096
        for _ in range(blocks):
            file.write(block)
        file.write(LINE * tail)


def measure(args, path):
    output = path / "stream.log"
    preload(output, args.preload_lines)
    initial_bytes = output.stat().st_size
    term = Terminal(args.binary, output, path, args.rows, args.cols)
    try:
        initial_ms = term.wait_status(lambda _, total, follow: total == args.preload_lines)
        if args.filter:
            # Process the mode change before sending the filter text to Bubble Tea.
            term.key(b":")
            deadline = time.monotonic() + 3
            while time.monotonic() < deadline:
                if select.select([term.master], [], [], .02)[0] and b"> _" in term.pump():
                    break
            else:
                raise RuntimeError("Filter editor did not open")
            term.key(args.filter.encode() + b"\r")
            applied = ("FILTER INPUT(':')  │  " + args.filter).encode()
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline:
                if select.select([term.master], [], [], .02)[0]:
                    if applied in term.pump():
                        break
            else:
                raise RuntimeError("Submitted filter was not displayed")
            term.wait_status(lambda cursor, total, follow: total == args.preload_lines and cursor > 0)
        term.key(b"G")
        term.wait_status(lambda cursor, total, follow: follow)
        return measure_stream(args, term, output, initial_ms, initial_bytes)
    finally:
        term.close()


def measure_stream(args, term, output, initial_ms, initial_bytes):
    sent = received = sent_bytes = 0
    last_rendered = term.status[1]
    sent_at = deque()
    screen_ms, ingress_ms, key_ms, frame_gaps_ms = [], [], [], []
    nav_ms = {"home": [], "end": []}
    pending = b""
    queued_at = 0.0
    start = last_frame = time.monotonic()
    next_batch = start
    next_key = start + .5
    editor = EditorProbe(start, args.filter) if args.editors else None
    key_at = None
    nav_action = None
    key_count = max_backlog = 0
    source_ms = []
    last_source = None
    input_open = args.live

    while time.monotonic() - start < args.seconds:
        now = time.monotonic()
        if not args.live and not pending and now >= next_batch:
            # Limit catch-up bursts if the producer was held by pipe backpressure.
            wanted = min(args.rate, max(1, int((now - start) * args.rate) - received))
            pending = LINE * wanted
            queued_at = now
            received += wanted
            next_batch = max(next_batch + .05, now)
        if now < start + args.seconds - .45 and editor is not None:
            editor.tick(term, now)
        if (args.keys or args.navigation) and key_at is None and now >= next_key:
            if args.navigation:
                nav_action = "home" if term.status[2] else "end"
                term.key(b"\x1b[H" if nav_action == "home" else b"G")
            else:
                term.key(b"?")
            key_at = now
            key_count += 1
            next_key = now + 1
        readable = [term.master]
        if input_open and not pending:
            readable.append(0)
        ready, writable, _ = select.select(readable, [term.writer] if pending else [], [], .01)
        if 0 in ready:
            pending = os.read(0, 65536)
            queued_at = time.monotonic()
            input_open = bool(pending)
            if pending:
                received += pending.count(b"\n")
                if last_source is not None:
                    source_ms.append((queued_at - last_source) * 1000)
                last_source = queued_at
        if writable:
            count = os.write(term.writer, pending)
            handed_off = time.monotonic()
            lines = pending.count(b"\n", 0, count)
            if lines:
                sent += lines
                sent_at.append((sent, handed_off, queued_at))
            sent_bytes += count
            pending = pending[count:]
        if term.master in ready:
            clean = term.pump()
            now = time.monotonic()
            if editor is not None:
                editor.observe(term, clean, now)
            if key_at is not None and b"Movement:" in clean:
                key_ms.append((now - key_at) * 1000)
                key_at = None
                term.key(b"\x1b")
            cursor, total, follow = term.status
            if key_at is not None and nav_action is not None:
                if nav_action == "home" and cursor == 1 and not follow:
                    nav_ms["home"].append((now - key_at) * 1000)
                    key_at = None
                elif nav_action == "end" and follow and cursor > 1:
                    nav_ms["end"].append((now - key_at) * 1000)
                    key_at = None
            if total is not None and total > last_rendered:
                frame_gaps_ms.append((now - last_frame) * 1000)
                last_frame = now
                last_rendered = total
                sequence = total - args.preload_lines
                while sent_at and sent_at[0][0] < sequence:
                    sent_at.popleft()
                if sent_at:
                    _, written, queued = sent_at[0]
                    screen_ms.append((now - written) * 1000)
                    ingress_ms.append((now - queued) * 1000)
        max_backlog = max(max_backlog, sent + args.preload_lines - last_rendered)

    if not received:
        raise RuntimeError("No complete lines received during the measurement")
    window_saved = output.stat().st_size - initial_bytes
    elapsed = time.monotonic() - start
    if key_at is not None and args.keys:
        # Close the overlay so Ctrl+C latency is measured independently.
        term.key(b"\x1b")
    if editor is not None and editor.active is not None:
        editor.finish(term, time.monotonic())
    final_ms = term.wait_status(lambda _, total, follow: total is not None and total >= args.preload_lines + sent)
    term.key(b"\x03")
    stop = time.monotonic()
    while time.monotonic() - stop < 3:
        if select.select([term.master], [], [], .01)[0]:
            try:
                term.pump()
            except RuntimeError:
                pass
        pid, status, usage = os.wait4(term.pid, os.WNOHANG)
        if pid:
            term.pid = None
            if status:
                raise RuntimeError(f"Logsee exited with wait status {status}")
            break
    else:
        raise RuntimeError("Logsee did not quit within 3 seconds")

    stored_at_exit = output.stat().st_size - initial_bytes
    if stored_at_exit != sent_bytes:
        raise RuntimeError(f"Sent {sent_bytes} bytes to Logsee but stored {stored_at_exit}")

    return {
        "mode": "live" if args.live else "synthetic",
        "binary": args.binary, "rows": args.rows, "cols": args.cols,
        "seconds": round(elapsed, 2), "configured_lines_per_second": args.rate if not args.live else None,
        "preload_lines": args.preload_lines, "filter": args.filter,
        "initial_count_ms": round(initial_ms, 2),
        "lines_received": received, "lines_written": sent,
        "lines_rendered_at_window_end": min(sent, last_rendered - args.preload_lines),
        "peak_lines_awaiting_frame": max_backlog,
        "bytes_written": sent_bytes, "bytes_stored_at_window_end": window_saved,
        "bytes_stored_at_exit": stored_at_exit,
        "source_read_gap_ms": summary(source_ms),
        "pipe_to_frame_ms": summary(screen_ms),
        "input_to_frame_ms": summary(ingress_ms),
        "frame_update_gap_ms": summary(frame_gaps_ms),
        "help_key_to_frame_ms": summary(key_ms),
        "navigation_to_frame_ms": {action: summary(values) for action, values in nav_ms.items()},
        "keys_sent": key_count,
        "editor_key_to_frame_ms": editor.result() if editor is not None else {},
        "final_frame_wait_ms": round(final_ms, 2),
        "quit_ms": round((time.monotonic() - stop) * 1000, 2),
        "process_cpu_seconds": round(usage.ru_utime + usage.ru_stime, 3),
        "peak_rss_kib_linux": usage.ru_maxrss,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=lambda path: str(Path(path).resolve()))
    parser.add_argument("--live", action="store_true", help="forward input from stdin")
    parser.add_argument("--rate", type=int, default=40, help="synthetic lines per second")
    parser.add_argument("--seconds", type=float, default=10)
    parser.add_argument("--preload-lines", type=int, default=1, help="seed the output file before startup")
    parser.add_argument("--filter", default="", help="apply a filter matching at least one preloaded line")
    keys = parser.add_mutually_exclusive_group()
    keys.add_argument("--keys", action="store_true", help="measure help key latency under load")
    keys.add_argument("--navigation", action="store_true", help="measure Home/G latency under load")
    parser.add_argument("--rows", type=int, default=30)
    parser.add_argument("--cols", type=int, default=160)
    parser.add_argument("--work-dir", type=Path, default=Path.cwd(), help="parent of the temporary output directory")
    keys.add_argument("--editors", action="store_true", help="measure filter/search triggers, typing and key bursts")
    args = parser.parse_args()
    if args.rate < 1 or not math.isfinite(args.seconds) or args.seconds <= 0 or args.preload_lines < 1:
        parser.error("rate and seconds must be positive and preload-lines must be positive")
    if args.rows < 10 or args.cols < 100 or args.rows > 1000 or args.cols > 1000:
        parser.error("use 10–1000 rows and 100–1000 columns")
    with tempfile.TemporaryDirectory(prefix="logsee-perf-", dir=args.work_dir.resolve()) as root:
        print(json.dumps(measure(args, Path(root)), indent=2))


if __name__ == "__main__":
    main()
