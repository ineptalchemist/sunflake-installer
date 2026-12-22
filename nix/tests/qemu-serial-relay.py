"""Relay QEMU's stdio serial to the test driver and a raw capture file.

The test driver consumes QEMU's serial stdout line by line, so a prompt that
does not end in a newline (login, sudo, LUKS) is not visible to the test
script until something echoes a newline. This wrapper runs QEMU with the
arguments the driver appends, forwards stdin/stdout unchanged, and tees every
byte QEMU writes to the raw capture path so tests can wait for those exact
prompts before typing a secret.
"""

import os
import signal
import subprocess
import sys
import threading


def write_all(fd: int, data: bytes) -> None:
    view = memoryview(data)
    while view:
        written = os.write(fd, view)
        view = view[written:]


def main() -> int:
    if len(sys.argv) < 3:
        print("usage: qemu-serial-relay RAW QEMU [ARGS...]", file=sys.stderr)
        return 2
    raw_path = sys.argv[1]
    args = sys.argv[2:]
    raw_fd = os.open(raw_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    child = subprocess.Popen(
        args,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        bufsize=0,
    )

    def forward_input() -> None:
        assert child.stdin is not None
        while True:
            try:
                data = os.read(0, 65536)
            except OSError:
                break
            if not data:
                break
            try:
                os.write(child.stdin.fileno(), data)
            except (BrokenPipeError, OSError):
                break
        try:
            child.stdin.close()
        except OSError:
            pass

    def forward_signal(signum: int, _frame: object) -> None:
        try:
            child.send_signal(signum)
        except ProcessLookupError:
            pass

    signal.signal(signal.SIGTERM, forward_signal)
    signal.signal(signal.SIGINT, forward_signal)
    threading.Thread(target=forward_input, daemon=True).start()

    try:
        assert child.stdout is not None
        while True:
            data = os.read(child.stdout.fileno(), 65536)
            if not data:
                break
            write_all(raw_fd, data)
            try:
                write_all(1, data)
            except BrokenPipeError:
                forward_signal(signal.SIGTERM, None)
                break
    finally:
        os.close(raw_fd)
        try:
            rc = child.wait(timeout=10)
        except subprocess.TimeoutExpired:
            child.kill()
            rc = child.wait()
    return rc


if __name__ == "__main__":
    sys.exit(main())
