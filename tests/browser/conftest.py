"""Fixtures shared by the browser tests.

There are two servers, not one. The diagram tests read a schema and must see
the same one on every run; the schema-editor tests create and drop tables for
real. Sharing a database between them would make each suite's result depend on
whether the other ran first, so each gets its own port, its own SQLite file,
and its own config.
"""

import os
import sqlite3
import subprocess
import time
import urllib.error
import urllib.request

import pytest
from playwright.sync_api import sync_playwright

HOST = "127.0.0.1"
PORT = int(os.environ.get("SEEDORA_TEST_PORT", "7801"))
BASE = f"http://{HOST}:{PORT}"
REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))


def build_seedora():
    """The binary is built rather than `go run`, so a compile error is a clear
    failure here instead of a timeout waiting for a port."""
    binary = os.path.join(REPO, "tmp", "seedora-browser-test")
    subprocess.run(
        ["go", "build", "-o", binary, "./cmd/seedora"],
        cwd=REPO, check=True,
    )
    return binary


def fresh_database(name, schema_file="demo_large.sql"):
    """A database built here from the schema rather than reused from tmp/.

    One of these tests seeds. A database left with rows in it collides on the
    first unique column the next time round and fails for a reason that has
    nothing to do with the page — which is exactly what `make demo-big` would
    hand over, since it does not rebuild a file that already exists.
    """
    db = os.path.join(REPO, "tmp", name)
    os.makedirs(os.path.dirname(db), exist_ok=True)
    if os.path.exists(db):
        os.remove(db)
    with open(os.path.join(REPO, "testdata", schema_file)) as f:
        conn = sqlite3.connect(db)
        conn.executescript(f.read())
        conn.close()
    return db


def start_server(binary, db, port, config_name):
    config = os.path.join(REPO, "tmp", config_name)
    if os.path.exists(config):
        os.remove(config)

    base = f"http://{HOST}:{port}"
    proc = subprocess.Popen(
        [binary, "--dsn", db, "--port", str(port), "--config", config],
        cwd=REPO,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        # The UI opens a browser tab on start, which is not wanted here.
        env={**os.environ, "BROWSER": "true", "DISPLAY": ""},
    )

    for _ in range(100):
        try:
            urllib.request.urlopen(f"{base}/api/state", timeout=1)
            break
        except (urllib.error.URLError, ConnectionError):
            if proc.poll() is not None:
                raise RuntimeError(f"server exited: {proc.stdout.read().decode()}")
            time.sleep(0.1)
    else:
        proc.kill()
        raise RuntimeError("server never came up")

    return proc, base


@pytest.fixture(scope="session")
def server():
    """A real seedora, built and run against the large demo schema."""
    proc, base = start_server(
        build_seedora(),
        fresh_database("browser-test.db"),
        PORT,
        "browser-test.yaml",
    )
    yield base
    proc.terminate()
    proc.wait(timeout=10)


@pytest.fixture(scope="session")
def editable_server():
    """A second server whose database the tests are free to change.

    The schema editor applies DDL. Pointing it at the diagram tests' database
    would leave tables behind that those tests then have to know about.
    """
    proc, base = start_server(
        build_seedora(),
        fresh_database("browser-schema-test.db"),
        PORT + 1,
        "browser-schema-test.yaml",
    )
    yield base
    proc.terminate()
    proc.wait(timeout=10)


@pytest.fixture(scope="session")
def browser():
    with sync_playwright() as p:
        b = p.chromium.launch(headless=True)
        yield b
        b.close()


def open_page(browser, base):
    """A page with console errors and failed requests collected.

    Both are assertions in their own right: the script has no error handling
    around most of what it does, so an exception leaves the page half drawn and
    otherwise silent.
    """
    context = browser.new_context(viewport={"width": 1600, "height": 1000})
    p = context.new_page()
    p.errors = []
    p.failures = []
    p.on("console", lambda m: p.errors.append(m.text) if m.type == "error" else None)
    p.on("pageerror", lambda e: p.errors.append(str(e)))
    p.on("requestfailed", lambda r: p.failures.append(f"{r.method} {r.url}"))

    p.goto(base, wait_until="networkidle")
    p.wait_for_selector("section.table", timeout=15000)
    return context, p


@pytest.fixture
def page(browser, server):
    context, p = open_page(browser, server)
    yield p
    context.close()


@pytest.fixture
def editable_page(browser, editable_server):
    """A page on the server whose schema may be changed."""
    context, p = open_page(browser, editable_server)
    yield p
    context.close()
