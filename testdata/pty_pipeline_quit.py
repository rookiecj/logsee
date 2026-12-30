#!/usr/bin/env python3
"""Check that quitting the CLI returns control to a job-control shell."""

import errno
import fcntl
import os
import pathlib
import pty
import select
import shlex
import signal
import struct
import sys
import tempfile
import termios
import time


def check_quit(binary, key):
    with tempfile.TemporaryDirectory(prefix="logsee-pipeline-") as home:
        shell, terminal = pty.fork()
        if shell == 0:
            env = dict(os.environ, HOME=home, TERM="xterm-256color", PS1="logsee-test> ", PROMPT_COMMAND="")
            os.execvpe("bash", ["bash", "--noprofile", "--norc", "-i"], env)

        output = bytearray()
        query_positions = {}

        def wait_for(marker, start=0):
            deadline = time.monotonic() + 4
            while marker not in output[start:] and time.monotonic() < deadline:
                if not select.select([terminal], [], [], 0.05)[0]:
                    continue
                try:
                    output.extend(os.read(terminal, 65536))
                except OSError as error:
                    if error.errno != errno.EIO:
                        raise
                    break
                for query, reply in (
                    (b"\x1b]11;?", b"\x1b]11;rgb:0000/0000/0000\x1b\\"),
                    (b"\x1b]10;?", b"\x1b]10;rgb:ffff/ffff/ffff\x1b\\"),
                    (b"\x1b[6n", b"\x1b[1;1R"),
                ):
                    location = output.find(query, query_positions.get(query, 0))
                    if location != -1:
                        os.write(terminal, reply)
                        query_positions[query] = location + len(query)
            assert marker in output[start:], f"missing {marker!r}: {output[-1200:]!r}"

        try:
            fcntl.ioctl(terminal, termios.TIOCSWINSZ, struct.pack("HHHH", 12, 110, 0, 0))
            wait_for(b"logsee-test> ")
            command = shlex.join([binary, "--log-type", "plain", "--out", home + "/out.log"])
            os.write(terminal, f"sh -c 'printf \"idle%s\\n\" -producer; exec sleep 300' | {command}\n".encode())
            wait_for(b"idle-producer")
            after_start = len(output)
            os.write(terminal, key)
            wait_for(b"\x1b[?1049l", after_start)
            wait_for(b"logsee-test> ", after_start)
            assert os.tcgetpgrp(terminal) == shell
            assert pathlib.Path(home, "out.log").read_bytes() == b"idle-producer\n"
            after_prompt = len(output)
            os.write(terminal, b'printf "pipeline-status:%s\\n" "${PIPESTATUS[*]}"\n')
            wait_for(b"pipeline-status:130 0", after_prompt)
            print(f"{key!r}: TUI restored the terminal and Bash returned to its prompt")
        finally:
            try:
                job = os.tcgetpgrp(terminal)
                if job > 1 and job != shell and os.getsid(job) == shell:
                    os.killpg(job, signal.SIGKILL)
            except ProcessLookupError:
                pass
            try:
                os.kill(shell, signal.SIGHUP)
            except ProcessLookupError:
                pass
            os.waitpid(shell, 0)
            os.close(terminal)


if __name__ == "__main__":
    binary = str(pathlib.Path(sys.argv[1]).resolve())
    check_quit(binary, b"q")
    check_quit(binary, b"\x03")
