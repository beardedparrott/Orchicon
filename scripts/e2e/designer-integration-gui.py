#!/usr/bin/env python3
"""designer-integration-gui.py — the END-TO-END INTEGRATION PROOF, GUI leg.

One browser session drives the shipped SPA against the DISPOSABLE fixture plane
(internal/testfixtures/filebrowsere2e) and answers the three integration clauses of the
work item:

  (a) SVG polish  — handles on a `<path>` and a `<g>`, `<text>` insert/edit, Layers and the
                    colour picker, all through real pointer events;
  (b) File->Designer — clicking `.md` / `.csv` / `.xlsx` in the chat FileRail opens the
                    Designer, and a turn-written project `.md` AND a conversation artifact
                    `.md` both auto-open it;
  (c) in-file search — the match counter cycles in `/files`, in the FileRail, and in the
                    Designer.

WHY A PYTHON SCRIPT AND NOT A PLAYWRIGHT SPEC. The capstone spec
(frontend/tests/file-browser-e2e.spec.ts) proves each surface SEPARATELY, against the plane as
that spec left it. What was missing was the JOINT: the same page, the same conversation, a Designer
opened by a click, then by an auto-open, then searched — because Tasks 1-3 each touched a different
file and only this ordering can show they still fit together. A spec would have to re-prove the
file-browser clauses too; this script proves only the joints and is cheap to re-run.

TWO REAL SERVERS, NO MOCKS. The plane is the production containment code served over Connect; the
SPA is `vite --config vite.file-browser-e2e.config.ts`, which proxies `/orchicon.api.v1` and
`/auth` to it. Nothing is routed or fulfilled by Playwright — if a request were mocked, the plane's
own access log would show a gap.

NEITHER PROD NOR THE HOST DEV INSTANCE IS TOUCHED. The plane binds 127.0.0.1:18081 and the dev
server 127.0.0.1:5175, both disposable. :8091 (prod) and :8080 (the host's dev plane) are never
contacted, which is also WHY the fixture plane exists rather than the real one.

Run:
    python3 scripts/e2e/designer-integration-gui.py

Exit code is 0 only when every check passes; each check prints PASS/FAIL with the observation it
made, and every phase leaves a PNG in --out so the pixels are the evidence, not the DOM alone.
"""

from __future__ import annotations

import argparse
import os
import re
import shutil
import signal
import socket
import subprocess
import sys
import time
from pathlib import Path

from playwright.sync_api import sync_playwright, TimeoutError as PWTimeout

REPO = Path(__file__).resolve().parents[2]
FRONTEND = REPO / "frontend"

PLANE_PORT = 18081
SPA_PORT = 5175
SPA_URL = f"http://127.0.0.1:{SPA_PORT}"
PLANE_URL = f"http://127.0.0.1:{PLANE_PORT}"

FIXTURE_ROOT = "/tmp/orchicon/fbe2e-integration"
CONVERSATION_ID = "c-fbe2e"
MAIN_PROJECT_ID = "p-main"
ACCESS_TOKEN = "fbe2e-access-token"

# The fixture plane's scripted write token (filebrowsere2e.WriteMDToken). The word AFTER it picks
# the target: `project` writes inside project_dir, `artifact` writes outside it.
WRITE_TOKEN = "FBE2E_WRITE_MD"


# --------------------------------------------------------------------------- harness

class Harness:
    """Records one line per check and keeps going: the value of this run is the FULL picture."""

    def __init__(self, out: Path) -> None:
        self.out = out
        self.results: list[tuple[bool, str]] = []

    def check(self, name: str, ok: bool, detail: str = "") -> bool:
        self.results.append((ok, name))
        print(f"  [{'PASS' if ok else 'FAIL'}] {name}" + (f" — {detail}" if detail else ""), flush=True)
        return ok

    def require(self, name: str, ok: bool, detail: str = "") -> bool:
        """A check whose failure invalidates the rest of its phase."""
        if not self.check(name, ok, detail) and not ok:
            raise CheckFailed(name)
        return ok


class CheckFailed(Exception):
    pass


def log(msg: str) -> None:
    print(msg, flush=True)


def shot(page, out: Path, name: str) -> str:
    out.mkdir(parents=True, exist_ok=True)
    path = out / f"{name}.png"
    page.screenshot(path=str(path), full_page=False)
    return str(path)


# --------------------------------------------------------------------------- servers

def free_port(port: int) -> bool:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.settimeout(0.4)
        return s.connect_ex(("127.0.0.1", port)) != 0


def wait_http(url: str, timeout: float) -> bool:
    import urllib.error
    import urllib.request

    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with urllib.request.urlopen(url, timeout=2) as resp:  # noqa: S310 - localhost only
                if resp.status < 500:
                    return True
        except urllib.error.HTTPError:
            return True  # a 4xx/5xx still means the server answered
        except OSError:
            time.sleep(0.4)
    return False


def start_servers(artifact_root: bool) -> tuple[list[subprocess.Popen], str]:
    """Rebuild the fixture, boot the plane, boot the SPA dev server. Returns the procs."""
    procs: list[subprocess.Popen] = []

    root = Path(FIXTURE_ROOT)
    if root.exists():
        shutil.rmtree(root, ignore_errors=True)

    env = dict(os.environ, E2E_PLANE_TARGET=PLANE_URL)
    log(f"== fixture: scripts/file-browser-e2e-fixture.sh {FIXTURE_ROOT}")
    fix = subprocess.run(
        ["bash", str(REPO / "scripts" / "file-browser-e2e-fixture.sh"), str(root)],
        capture_output=True, text=True, check=False,
    )
    if fix.returncode != 0:
        raise RuntimeError(f"fixture script failed: {fix.stderr.strip()[:400]}")
    printed = dict(
        line.split("=", 1) for line in fix.stdout.splitlines() if "=" in line
    )
    project_dir = printed.get("PROJECT_DIR", str(root / "project"))
    artifact_dir = printed.get("ARTIFACT_DIR", "")
    if not artifact_root or not Path(artifact_dir).is_dir():
        artifact_dir = ""

    log("== plane: go build ./internal/testfixtures/filebrowsere2e/cmd/filebrowsere2e")
    plane_bin = "/tmp/orchicon/fbe2e-integration-plane"
    build = subprocess.run(
        ["go", "build", "-o", plane_bin,
         "./internal/testfixtures/filebrowsere2e/cmd/filebrowsere2e"],
        cwd=REPO, capture_output=True, text=True, check=False,
    )
    if build.returncode != 0:
        raise RuntimeError(f"plane build failed: {build.stderr.strip()[:400]}")

    plane_cmd = [
        plane_bin, "-addr", f"127.0.0.1:{PLANE_PORT}",
        "-main-dir", project_dir, "-broken-dir", str(root / "missing-dir"),
    ]
    if artifact_dir:
        plane_cmd += ["-artifact-root", artifact_dir]
    log(f"== plane: {' '.join(plane_cmd)}")
    procs.append(subprocess.Popen(plane_cmd, cwd=REPO, stdout=subprocess.DEVNULL,
                                  stderr=subprocess.DEVNULL, env=env))
    if not wait_http(f"{PLANE_URL}/healthz", 60):
        raise RuntimeError("fixture plane never answered /healthz")
    log(f"   plane up (artifacts={'on' if artifact_dir else 'OFF'})")

    log(f"== spa: npx vite --config vite.file-browser-e2e.config.ts --port {SPA_PORT}")
    procs.append(subprocess.Popen(
        ["npx", "vite", "--config", "vite.file-browser-e2e.config.ts",
         "--port", str(SPA_PORT), "--strictPort"],
        cwd=FRONTEND, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, env=env,
    ))
    if not wait_http(SPA_URL, 180):
        raise RuntimeError("SPA dev server never answered")
    log("   spa up")
    return procs, project_dir


def stop(procs: list[subprocess.Popen]) -> None:
    for p in procs:
        if p.poll() is None:
            p.send_signal(signal.SIGTERM)
    for p in procs:
        try:
            p.wait(timeout=10)
        except subprocess.TimeoutExpired:
            p.kill()


# --------------------------------------------------------------------------- page setup

def seed(page, *, files_page: bool = False, selected_path: str = "") -> None:
    """Put the SPA's session and (optionally) the /files selection in place.

    The access token lives in MEMORY (auth/session.ts) and is stashed in sessionStorage, so it has
    to be seeded BEFORE the bundle runs — an addInitScript is the only way, exactly as the
    capstone spec does it. It is added ONCE: add_init_script accumulates, and re-adding it on every
    navigation would stack an unbounded list of identical scripts on a long run.
    """
    if not getattr(page, "_seeded", False):
        page.add_init_script(
            f'sessionStorage.setItem("orchicon_access_token", {ACCESS_TOKEN!r});'
        )
        page._seeded = True  # noqa: SLF001 - a per-page memo, not product state
    if files_page:
        page.add_init_script(
            "localStorage.setItem('files-page:projectId', JSON.stringify("
            f"{MAIN_PROJECT_ID!r}));"
            "localStorage.setItem('files-page:tab', JSON.stringify('file'));"
            + (f"localStorage.setItem('files-page:selectedPath', JSON.stringify({selected_path!r}));"
               if selected_path else "")
        )


def open_ask(page, *, files_tab: bool = True) -> None:
    seed(page)
    page.goto(f"/ask-orchicon?conversationId={CONVERSATION_ID}", wait_until="domcontentloaded")
    page.wait_for_selector('[data-testid="ask-chat-column"]', timeout=60_000)
    if files_tab:
        open_workbench_files(page)


def reset_rail_tab(page) -> None:
    """Force the chat rail back to its TREE tab.

    The tab is persisted (ask-orchicon:fileTab) and a tree click switches it to "file", so any LATER
    tree_click in the same context finds no tree at all and times out on a row that is rendered but
    not in the DOM. Resetting before every click is what makes the search phase's three surfaces
    independent of the order they ran in.
    """
    tab = page.locator('[data-testid="file-rail"] [data-rail-tab="tree"]')
    if tab.count():
        try:
            tab.first.click(timeout=5_000)
            page.wait_for_timeout(200)
        except PWTimeout:
            pass


def open_workbench_files(page) -> None:
    """Open the workbench rail on the Files tab.

    The ActivityBar button is a TOGGLE and the rail remembers its last tab across navigations, so
    a blind click closes it the second time. Only click when the rail is genuinely absent, then
    re-check — otherwise the whole phase dies on "waiting for file-rail to be visible".
    """
    rail = page.locator('[data-testid="file-rail"]')
    for attempt in range(3):
        if rail.count() and rail.first.is_visible():
            return
        btn = page.locator('[data-testid="activity-files"]')
        if btn.count():
            btn.first.click()
        try:
            rail.first.wait_for(state="visible", timeout=15_000)
            return
        except PWTimeout:
            continue
    raise CheckFailed("file-rail never became visible (ActivityBar toggle did not open it)")


def source_text(page) -> str:
    """The SVG source textarea's VALUE.

    `inner_text()` returns "" for a <textarea> — it reports rendered text, and a form control's
    content is not rendered text. Reading it that way makes every "the document changed" check
    compare "" to "" and pass or fail at random.
    """
    el = page.locator('[data-testid="designer-svg-source"]').first
    return el.input_value() if el.count() else ""


# The composer is identified by its PLACEHOLDER, not by ancestry.
#
# `textarea.first` is wrong because the SVG Designer's source editor is a textarea and the workbench
# restores its last pane across navigations — the first textarea on the page becomes the SOURCE
# EDITOR, and typing the scripted turn into it edits the SVG instead of sending a message.
#
# `[data-testid="ask-chat-column"] textarea` is ALSO wrong: the composer renders OUTSIDE that
# column (routes/ask-orchicon.tsx mounts it as a sibling), so the locator matches nothing and the
# click blocks until timeout. The placeholder is the stable, unambiguous handle: the Designer's
# source textarea has aria-label "SVG source" and no such placeholder.
COMPOSER = 'textarea[placeholder="Ask Orchicon Anything..."]'


def composer(page):
    return page.locator(COMPOSER).first


def send_and_wait(page, text: str, h: Harness, name: str) -> bool:
    """Type the scripted turn into the composer and send it.

    The VERDICT is not made here. Whether the turn produced the auto-open is decided by the
    caller's designer-canvas wait, which is the actual product behaviour under test. Asserting on
    transcript-text growth here produced false negatives (the echoed user row is not necessarily
    rendered inside ask-chat-column, and the fixture's turn may not echo at all), so this only
    sends and settles.
    """
    box = composer(page)
    box.click()
    box.fill(text)
    box.press("Enter")
    page.wait_for_timeout(1500)
    # The send is verified by the TRANSCRIPT, not by the composer's value: a sent turn clears the
    # box, and an unsent one leaves the token sitting there. This is the cheapest possible check
    # that the turn actually reached the plane.
    if text not in page.locator("body").inner_text():
        return False
    return True


def tree_click(page, name: str, *, rail: str = '[data-testid="file-rail"]') -> None:
    """Click a file row by name inside the given scope, expanding collapsed dirs as needed.

    `rail` may be "body": the /files page renders the SHARED FileRail with layout="page", which
    has no `file-rail` testid at all, so scoping there by testid matches nothing.

    The rail is forced back to its tree tab first, because a previous click left it on "file".
    """
    if rail != "body":
        reset_rail_tab(page)
    scope = page.locator("body" if rail == "body" else rail).first
    row = scope.locator(f'button[data-kind="file"]:has-text("{name}")').first
    # Let the tree populate before looking for the row: on a cold context the file list is an
    # async project read, and clicking before it lands finds neither the row nor any dir to expand.
    try:
        scope.locator('button[data-kind="file"], button[data-kind="dir"]').first.wait_for(
            timeout=15_000)
    except PWTimeout:
        pass
    for _ in range(6):
        if row.count():
            break
        # expand every collapsed dir so the target is reachable without guessing the path
        dirs = scope.locator('button[data-kind="dir"][aria-expanded="false"]')
        if not dirs.count():
            break
        dirs.first.click()
        page.wait_for_timeout(250)
    row.click(timeout=30_000)
    page.wait_for_timeout(600)


def designer_kind(page) -> str:
    el = page.locator('[data-testid="designer-canvas"]').first
    return el.get_attribute("data-kind") or "" if el.count() else ""


def designer_name(page) -> str:
    el = page.locator('[data-testid="designer-asset-name"]').first
    return (el.inner_text().strip() if el.count() else "")


def open_find(page, query: str) -> str:
    """Open a pane's find bar and type the query. Returns the counter's text."""
    page.locator('[data-testid="find-in-file-open"]').first.click()
    box = page.locator('[data-testid="find-in-file-input"]').first
    box.fill(query)
    page.wait_for_timeout(400)
    return page.locator('[data-testid="find-in-file-count"]').first.inner_text().strip()


def cycle_find(page, want_total: int) -> tuple[str, str]:
    """Press Next twice; returns (label after 1st next, label after 2nd)."""
    labels = []
    for _ in range(2):
        page.locator('[data-testid="find-in-file-next"]').first.click()
        page.wait_for_timeout(300)
        labels.append(page.locator('[data-testid="find-in-file-count"]').first.inner_text().strip())
    return labels[0], labels[1]


# --------------------------------------------------------------------------- (a) SVG

def phase_svg(page, out: Path, h: Harness) -> None:
    log("\n== (a) SVG polish: handles, text, Layers, colour picker")
    open_ask(page)
    tree_click(page, "apple-touch-icon.svg")

    try:
        page.wait_for_selector('[data-testid="svg-designer"]', timeout=30_000)
    except PWTimeout:
        h.require("svg designer opens from a FileRail click", False,
                  f"designer-canvas kind={designer_kind(page)!r}")
        return
    h.check("svg designer opens from a FileRail click", True,
            f"asset={designer_name(page)!r} kind={designer_kind(page)!r}")
    shot(page, out, "a1-svg-designer-open")

    # --- handles on a <path> and on a <g>, selected through the Layers panel -------------
    # The Layers rows are the DETERMINISTIC way to select an element: clicking a shape in the
    # canvas depends on where the icon's curves happen to fall, while a layer row names it.
    selects = page.locator('[data-testid^="designer-svg-layer-select-"]')
    labels = []
    for i in range(selects.count()):
        labels.append((i, selects.nth(i).inner_text().strip().replace("\n", " ")))
    log(f"   layers: {[t for _, t in labels]}")

    def layer_index(*words: str) -> int | None:
        for i, text in labels:
            low = text.lower()
            if all(w in low for w in words):
                return i
        return None

    for label, words in (("<path>", ("path",)), ("<g>", ("g",))):
        idx = layer_index(*words)
        if idx is None:
            h.check(f"handles appear on the selected {label}", False,
                    f"no layer row matched {words}; saw {[t for _, t in labels]}")
            continue
        selects.nth(idx).click()
        page.wait_for_timeout(500)
        handles = page.locator('[data-testid^="designer-svg-handle-"]')
        sel = page.locator('[data-testid="designer-svg-selection"]')
        n = handles.count()
        ok = n >= 4 and sel.count() > 0
        h.check(f"handles appear on the selected {label}", ok,
                f"layer={labels[idx][1][:40]!r} handles={n} selection={sel.count() > 0}")
        if label == "<path>":
            shot(page, out, "a2-svg-path-handles")

    # --- resize by dragging a handle ----------------------------------------------------
    # hover() rather than raw coordinates: it performs the actionability checks (visible, stable,
    # RECEIVES EVENTS) and parks the real pointer on the element, so the pointerdown lands on the
    # handle instead of on empty canvas. An empty-canvas press with Select active starts a PAN
    # drag, and onPointerUp returns early for a pan — the document would not move and the check
    # would fail for a reason that has nothing to do with the handles.
    page.locator('[data-testid="designer-svg-tool-select"]').first.click()
    se = page.locator('[data-testid="designer-svg-handle-se"]')
    before = source_text(page)
    if se.count():
        # bounding_box + RAW mouse, NOT hover(): an 8x8 SVG <rect> handle routinely fails
        # Playwright's hover actionability (stability / "receives events" at the centre of a tiny
        # scaled rect), while a pointerdown at the rect's OWN client coordinates lands on it.
        box = se.first.bounding_box()
        if box:
            cx, cy = box["x"] + box["width"] / 2, box["y"] + box["height"] / 2
            page.mouse.move(cx, cy)
            page.mouse.down()
            page.mouse.move(cx + 26, cy + 26, steps=12)
            page.mouse.up()
            page.wait_for_timeout(700)
            after = source_text(page)
            err = page.locator('[data-testid="designer-svg-op-error"]')
            h.check("dragging a handle rewrites the document", after != before,
                    f"source changed={after != before} len {len(before)}->{len(after)}"
                    + (f" op-error={err.inner_text()[:80]!r}" if err.count() else ""))
            shot(page, out, "a3-svg-handle-resize")
        else:
            h.check("dragging a handle rewrites the document", False, "se handle has no box")
    else:
        h.check("dragging a handle rewrites the document", False, "no se handle in the DOM")

    # --- <text> insert + edit -----------------------------------------------------------
    # TWO gestures, because the product needs two. The text TOOL places a <text> on a single
    # click (and then hands the tool back to select); the inline editor opens only on a
    # DOUBLE-CLICK over a <text> with the select tool active. Asserting the editor after one
    # click tests nothing about the editor.
    page.locator('[data-testid="designer-svg-tool-text"]').first.click()
    canvas = page.locator('[data-testid="designer-svg-canvas"]').first
    cb = canvas.bounding_box()
    if not cb:
        h.check("the text tool inserts a <text>", False, "canvas has no box")
        return
    # A CLEAN DESIGNER, freshly reopened. The drag above may have left an operation-error banner or
    # a moved element, and both shift the toolbar — which is how the text tool's own button started
    # timing out for reasons that had nothing to do with the text tool. Reopening costs one click
    # and makes this check independent of the drag's outcome.
    tree_click(page, "apple-touch-icon.svg")
    page.wait_for_selector('[data-testid="svg-designer"]', timeout=30_000)

    # The VIEWPORT, not the canvas host div: the host is the element the SVG is injected into and
    # the pointer handlers live on the viewport that wraps it. Aiming at the viewport's own box is
    # what guarantees the coordinates are inside the drawing surface the handlers measure.
    vp = page.locator('[data-testid="designer-svg-viewport"]').first
    vb = vp.bounding_box() if vp.count() else None
    cb = vb or cb
    if not cb:
        h.check("the text tool inserts a <text>", False, "neither viewport nor canvas has a box")
        return
    cx, cy = cb["x"] + cb["width"] * 0.5, cb["y"] + cb["height"] * 0.5
    page.locator('[data-testid="designer-svg-tool-text"]').first.click(timeout=10_000)
    page.mouse.click(cx, cy)
    page.wait_for_timeout(700)
    inserted = "<text" in source_text(page)
    err = page.locator('[data-testid="designer-svg-op-error"]')
    h.check("the text tool inserts a <text>", inserted,
            f"document contains <text>={inserted}"
            + (f" op-error={err.inner_text()[:90]!r}" if err.count() else ""))
    shot(page, out, "a4-svg-text-inserted")

    page.mouse.dblclick(cx, cy)
    page.wait_for_timeout(600)
    editor = page.locator('[data-testid="designer-svg-text-editor"]')
    if not editor.count():
        # The first double-click may have landed on the icon underneath rather than the new
        # <text>; nudge and retry before calling the editor missing.
        page.mouse.dblclick(cx + 14, cy - 10)
        page.wait_for_timeout(600)
    h.check("double-click opens the inline <text> editor", editor.count() > 0,
            f"text-editor={editor.count()}")
    if editor.count():
        editor.first.fill("FBE2E TEXT")
        page.keyboard.press("Enter")
        page.wait_for_timeout(700)
        after = source_text(page)
        h.check("typed text lands in the document", "FBE2E TEXT" in after,
                f"source contains token={'FBE2E TEXT' in after}")
        shot(page, out, "a5-svg-text-edited")

    # --- colour picker ------------------------------------------------------------------
    page.locator('[data-testid="designer-svg-tool-select"]').first.click()
    idx = layer_index("path") if labels else None
    if idx is not None:
        page.locator('[data-testid^="designer-svg-layer-select-"]').nth(idx).click()
        page.wait_for_timeout(400)
    inspector = page.locator('[data-testid="designer-svg-inspector"]')
    picker = page.locator('[data-testid="designer-svg-inspector"] input[type="color"]')
    h.check("the inspector renders a colour picker", picker.count() > 0,
            f"inspector={inspector.count()} pickers={picker.count()}")
    if picker.count():
        b = source_text(page)
        # input[type=color] ignores fill(); set the value and fire the events React listens to.
        picker.first.evaluate(
            """(el, v) => {
                const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
                setter.call(el, v);
                el.dispatchEvent(new Event('input', { bubbles: true }));
                el.dispatchEvent(new Event('change', { bubbles: true }));
            }""",
            "#ff0055",
        )
        page.wait_for_timeout(800)
        a = source_text(page)
        h.check("the colour picker rewrites the document", a != b,
                f"source changed={a != b}")
        shot(page, out, "a6-svg-color-picker")
    else:
        h.check("the colour picker rewrites the document", False, "no picker to drive")

    # --- Layers panel: reorder through the inspector -----------------------------------
    fwd = page.locator('[data-testid="designer-svg-bring-forward"]')
    back = page.locator('[data-testid="designer-svg-send-backward"]')
    h.check("Layers reordering controls are wired", fwd.count() > 0 and back.count() > 0,
            f"bring-forward={fwd.count()} send-backward={back.count()}")


# --------------------------------------------------------------------------- (b) File->Designer

def phase_file_to_designer(page, out: Path, h: Harness, *, artifact: bool) -> None:
    log("\n== (b) File->Designer: .md / .csv / .xlsx clicks, project .md, artifact .md")

    for name, want_kind, want_label in (
        ("README.md", "markdown", "markdown"),
        ("data.csv", "table", "csv"),
        ("book.xlsx", "table", "xlsx"),
    ):
        open_ask(page)
        try:
            tree_click(page, name)
            page.wait_for_selector('[data-testid="designer-canvas"]', timeout=30_000)
            kind = designer_kind(page)
            got = designer_name(page)
            ok = kind == want_kind
            h.check(f"chat FileRail click on .{want_label} opens the {want_kind} Designer", ok,
                    f"asset={got!r} kind={kind!r} (want {want_kind!r})")
            shot(page, out, f"b-{want_label}-designer")
        except (PWTimeout, CheckFailed) as exc:
            h.check(f"chat FileRail click on .{want_label} opens the {want_kind} Designer",
                    False, f"{type(exc).__name__}: {str(exc)[:120]}")

    # --- a turn-written PROJECT .md auto-opens ----------------------------------------
    open_ask(page)
    sent = send_and_wait(page, f"{WRITE_TOKEN} project", h, "scripted project turn reached the plane")
    h.check("the scripted project turn reached the plane", sent,
            "the token never appeared in the transcript — the composer send did not land")
    try:
        page.wait_for_selector('[data-testid="designer-canvas"]', timeout=60_000)
        kind, got = designer_kind(page), designer_name(page)
        h.check("a turn-written project .md auto-opens in the Designer",
                kind == "markdown" and "agent-written" in got,
                f"asset={got!r} kind={kind!r}")
        shot(page, out, "b-project-md-autopen")
    except PWTimeout:
        h.check("a turn-written project .md auto-opens in the Designer", False,
                "no designer-canvas within 60s of the scripted turn")

    # --- a turn-written ARTIFACT .md auto-opens ---------------------------------------
    if not artifact:
        h.check("a conversation artifact .md auto-opens in the Designer", False,
                "plane started WITHOUT -artifact-root; leg not exercised")
        return
    open_ask(page)
    sent = send_and_wait(page, f"{WRITE_TOKEN} artifact", h, "scripted artifact turn reached the plane")
    h.check("the scripted artifact turn reached the plane", sent,
            "the token never appeared in the transcript — the composer send did not land")
    try:
        page.wait_for_selector('[data-testid="designer-canvas"]', timeout=60_000)
        kind, got = designer_kind(page), designer_name(page)
        h.check("a conversation artifact .md auto-opens in the Designer",
                kind == "markdown" and "plan" in got,
                f"asset={got!r} kind={kind!r}")
        shot(page, out, "b-artifact-md-autopen")
    except PWTimeout:
        h.check("a conversation artifact .md auto-opens in the Designer", False,
                "no designer-canvas within 60s of the scripted artifact turn")


# --------------------------------------------------------------------------- (c) search

# THE WITNESS TOKEN. It must appear AT LEAST TWICE in the searched file, because cycling only
# means something with two matches: with one, Next is a no-op and the counter never changes. It
# also must be PRESENT — a zero-match query leaves `find-in-file-next` disabled, and Playwright's
# click then blocks for the whole timeout waiting for an element that will never become
# actionable, which reads as "the bar is broken" when the bar is fine.
#
# `item` occurs exactly twice in the fixture's README.md ("- item one" / "- item two").
SEARCH_QUERY = "item"


def phase_search(page, out: Path, h: Harness) -> None:
    log(f"\n== (c) in-file search cycles matches ({SEARCH_QUERY!r}): /files, FileRail, Designer")

    def cycles(name: str, detail_extra: str = "") -> None:
        try:
            page.wait_for_selector('[data-testid="find-in-file-open"]', timeout=20_000)
            first = open_find(page, SEARCH_QUERY)
            nxt = page.locator('[data-testid="find-in-file-next"]').first
            if not nxt.is_enabled():
                h.check(name, False, f"query {SEARCH_QUERY!r} matched 0 files — Next is disabled")
                return
            l1, l2 = cycle_find(page, 1)
            h.check(name,
                    bool(re.match(r"^\d+ / \d+[+]?$", first)) and l1 != first,
                    f"initial={first!r} after next={l1!r} then={l2!r}{detail_extra}")
        except (PWTimeout, CheckFailed) as exc:
            h.check(name, False, f"{type(exc).__name__}: {str(exc)[:140]}")

    # --- /files: drive the TREE, do not seed the selection --------------------------
    # Seeding `files-page:selectedPath` does NOT open the file: the page reconciles the restored
    # path against the project it resolves, and with the project picker itself unfilled the
    # selection is dropped — the page comes up on "Select a file to view its contents." with no
    # find bar. Clicking the row is the real client surface and always works. Note also that
    # layout="page" gives the rail NO `file-rail` testid, so the scope here is the body.
    seed(page, files_page=True)
    page.goto("/files", wait_until="domcontentloaded")
    try:
        tree_click(page, "README.md", rail="body")
        cycles("/files find bar counts and cycles")
    except (PWTimeout, CheckFailed) as exc:
        h.check("/files find bar counts and cycles", False,
                f"{type(exc).__name__}: {str(exc)[:140]}")
    shot(page, out, "c1-files-search")

    # --- the chat FileRail's OWN text view ------------------------------------------
    # A tree click on the ASK page opens the Designer (that is the whole point of Task 2), so the
    # rail's own File pane is reached by clicking the row FIRST and then switching the rail to its
    # "file" tab — the selection survives, so the pane renders with the find bar intact.
    open_ask(page)
    try:
        tree_click(page, "README.md")
        page.wait_for_selector('[data-testid="designer-canvas"]', timeout=30_000)
        page.locator('[data-testid="file-rail"] [data-rail-tab="file"]').first.click(timeout=10_000)
        cycles("chat FileRail find bar counts and cycles")
    except (PWTimeout, CheckFailed) as exc:
        h.check("chat FileRail find bar counts and cycles", False,
                f"{type(exc).__name__}: {str(exc)[:140]}")
    shot(page, out, "c2-filerail-search")

    # --- the Designer (markdown surface) ----------------------------------------------
    open_ask(page)
    try:
        tree_click(page, "README.md")
        page.wait_for_selector('[data-testid="designer-canvas"]', timeout=30_000)
        cycles("Designer find bar counts and cycles", f" asset={designer_name(page)!r}")
    except (PWTimeout, CheckFailed) as exc:
        h.check("Designer find bar counts and cycles", False,
                f"{type(exc).__name__}: {str(exc)[:140]}")
    shot(page, out, "c3-designer-search")


# --------------------------------------------------------------------------- main

def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--out", default="/tmp/orchicon/ac", help="PNG output directory")
    ap.add_argument("--keep", action="store_true", help="leave the servers running")
    ap.add_argument("--no-artifacts", action="store_true",
                    help="start the plane WITHOUT -artifact-root (project leg only)")
    args = ap.parse_args()

    out = Path(args.out)
    h = Harness(out)

    if not free_port(PLANE_PORT) or not free_port(SPA_PORT):
        log(f"REFUSING to start: {PLANE_PORT} or {SPA_PORT} is already in use — reusing a server "
            "this run did not start would make every observation a statement about unknown code.")
        return 2

    try:
        procs, project_dir = start_servers(artifact_root=not args.no_artifacts)
    except RuntimeError as exc:
        log(f"SETUP FAILED: {exc}")
        return 2

    exit_code = 0
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch(args=["--no-sandbox"])

            def run_phase(name, fn):
                """A FRESH browser context per phase.

                The workbench persists its open pane, so a Designer left open by one phase becomes
                the page's FIRST textarea and covers the next phase's tree — which is exactly how
                the composer and tree locators started timing out mid-run. Isolation removes that
                cross-phase leak without weakening any individual check.
                """
                ctx = browser.new_context(viewport={"width": 1600, "height": 900},
                                          base_url=SPA_URL)
                page = ctx.new_page()
                page.set_default_timeout(20_000)
                nonlocal exit_code
                try:
                    fn(page)
                except Exception as exc:  # noqa: BLE001 - report, do not abort the run
                    log(f"!! phase {name} aborted: {type(exc).__name__}: {str(exc)[:200]}")
                    h.check(f"phase {name} completed without wedging", False,
                            f"{type(exc).__name__}: {str(exc)[:120]}")
                    exit_code = 1
                finally:
                    ctx.close()

            run_phase("svg", lambda pg: phase_svg(pg, out, h))
            run_phase("file-to-designer",
                      lambda pg: phase_file_to_designer(pg, out, h,
                                                        artifact=not args.no_artifacts))
            run_phase("search", lambda pg: phase_search(pg, out, h))
            browser.close()
    finally:
        if not args.keep:
            stop(procs)

    log("\n== summary")
    failed = [n for ok, n in h.results if not ok]
    for ok, n in h.results:
        print(f"  {'PASS' if ok else 'FAIL'}  {n}")
    log(f"\n{len(h.results) - len(failed)}/{len(h.results)} checks passed; PNGs in {out}")
    if failed:
        log("FAILED: " + "; ".join(failed))
        return 1
    return exit_code


if __name__ == "__main__":
    sys.exit(main())