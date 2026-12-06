"""Measure the real Operator terminal on a local POSIX pseudo-terminal."""

import argparse
import contextlib
import errno
import fcntl
import http.client
import http.server
import json
import os
from pathlib import Path
import pty
import re
import select
import sqlite3
import struct
import subprocess
import tempfile
import termios
import threading
import time
from urllib.parse import urlsplit


PROMPTS = {
    "multiply": "What is 8 multiplied by 7? Answer with just the number.",
    "extract": "From the text 'Mina booked room 407 on Tuesday', return only the room number.",
    "seasons": "Explain in at most two sentences why seasons occur on Earth.",
    "interval": "Only the sample mean, 12.3, is known. Can we compute an exact numerical 95% confidence interval? Give one sentence.",
    "horses": "25 horses, five lanes, no times or ties, fixed relative speeds. Identify the fastest three in seven races. Name all possible top-three horses after race six and the entrants for race seven. Be concise.",
}
GO_PROMPT = (
    "Write only the Go function StableUnique(input []int) []int. Preserve first-seen order, "
    "return nil for nil input and a non-nil empty slice for empty non-nil input. "
    "The result must not share backing storage with the input. Use expected O(n) time. "
    "No package, imports, or markdown."
)
ANSI = re.compile(rb"\x1b\[[0-?]*[ -/]*[@-~]")
BODY = re.compile(r"Total response time[^\n]*\n\s*\n(\S)")
READY = "Ask a question or type /help"


@contextlib.contextmanager
def capture_drafts(upstream):
    """Forward only native Ollama requests; the cloud client runs independently."""
    target = urlsplit(upstream)
    if (target.scheme != "http" or target.hostname not in ("localhost", "127.0.0.1", "::1")
            or target.username or target.password or target.path not in ("", "/")
            or target.query or target.fragment):
        raise ValueError("the benchmark expects a local HTTP Ollama endpoint")
    drafts = []

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_POST(self):
            if self.path not in ("/api/generate", "/api/chat"):
                self.send_error(404)
                return
            request = self.rfile.read(int(self.headers["Content-Length"]))
            connection = http.client.HTTPConnection(target.hostname, target.port, timeout=120)
            try:
                connection.request("POST", self.path, request, {"Content-Type": "application/json"})
                response = connection.getresponse()
                data = response.read()
                if self.path == "/api/chat" and response.status == 200:
                    messages = json.loads(request)["messages"]
                    if messages[0]["role"] == "user":
                        drafts.append((messages[-1]["content"], json.loads(data)["message"]["content"]))
                self.send_response(response.status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)
            finally:
                connection.close()

        def log_message(self, *args):
            pass

    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}", drafts
        finally:
            server.shutdown()
            thread.join()


def terminal_turn(binary, config, env, prompt, *, session=None):
    master, slave = pty.openpty()
    try:
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 60, 200, 0, 0))
        command = [binary, "-config", config]
        if session is not None:
            command.extend(["-session", session])
        process = subprocess.Popen(
            command, stdin=slave, stdout=slave, stderr=slave, env=env
        )
    except BaseException:
        os.close(master)
        raise
    finally:
        os.close(slave)
    try:
        deadline = time.monotonic() + 300
        data = bytearray()
        start = visible = None
        while time.monotonic() < deadline:
            if not select.select([master], [], [], 1)[0]:
                continue
            try:
                chunk = os.read(master, 65536)
            except OSError as error:
                if error.errno != errno.EIO:
                    raise
                break
            if not chunk:
                break
            received = time.monotonic()
            data.extend(chunk)
            text = ANSI.sub(b"", data).decode(errors="replace").replace("\r", "")
            if start is None:
                if READY in text:
                    os.write(master, prompt.encode())
                    start = time.monotonic()
                    os.write(master, b"\r")
                    data.clear()
                continue
            body = BODY.search(text)
            if body and visible is None:
                visible = received - start
            if body and "\nRouting\n" in text[body.start(1):] and "\nExecution\n" in text:
                answer = text[body.start(1):].split("\nRouting\n", 1)[0].rstrip()
                os.write(master, b"/exit\r")
                return visible, answer
        raise RuntimeError("no complete terminal answer arrived before timeout or process exit")
    finally:
        try:
            process.wait(timeout=2)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()
        os.close(master)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--ollama", required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--passes", type=int, default=2)
    parser.add_argument("--model", help="Ollama model tag to use for the local draft and judge")
    parser.add_argument("--include-go", action="store_true", help="append the StableUnique coding exercise")
    args = parser.parse_args()
    if args.passes < 1 or not os.getenv("OPENAI_API_KEY"):
        parser.error("set OPENAI_API_KEY and use a positive number of passes")
    with tempfile.TemporaryDirectory() as directory, capture_drafts(args.ollama) as (endpoint, drafts):
        database = Path(directory) / "history.sqlite3"
        config = Path(directory) / "operator.yaml"
        settings = {"database": str(database)}
        if args.model:
            settings["local"] = {"model": args.model}
        config.write_text(json.dumps(settings))
        prompts = PROMPTS.copy()
        if args.include_go:
            prompts["go"] = GO_PROMPT
        env = dict(os.environ, TERM="xterm-256color", NO_COLOR="1", OPERATOR_OLLAMA_ENDPOINT=endpoint)
        with args.output.open("x") as output:
            for iteration in range(1, args.passes + 1):
                for position, (name, prompt) in enumerate(prompts.items(), 1):
                    drafts.clear()
                    visible, answer = terminal_turn(args.binary.resolve(), config, env, prompt)
                    with contextlib.closing(sqlite3.connect(database)) as db:
                        turn_id = (iteration - 1) * len(prompts) + position
                        saved = db.execute("SELECT metadata FROM inference WHERE id = ?", (turn_id,)).fetchone()
                        if saved is None:
                            raise RuntimeError("missing metadata for this turn")
                        record = json.loads(saved[0])
                    if record.get("error") or not record.get("selected"):
                        raise RuntimeError("a turn failed; check endpoint and credentials")
                    if len(drafts) != 1 or drafts[0][0] != prompt:
                        raise RuntimeError("could not pair the draft with its prompt")
                    row = dict(iteration=iteration, prompt=name, terminal_seconds=visible,
                               draft=drafts[0][1], answer=answer, record=record)
                    output.write(json.dumps(row, ensure_ascii=False) + "\n")
                    output.flush()
                    print(f"{iteration} {name}: {record['selected']} {visible:.2f}s", flush=True)


if __name__ == "__main__":
    main()
