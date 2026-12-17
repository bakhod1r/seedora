"""The context menus, in a real browser.

They replace the browser's own, which over a diagram has nothing to offer, so
two things have to hold at once: the application's menu opens, and the
browser's does not. Neither is visible to `tests/ui/` — a right click needs a
document and a box model.
"""

from playwright.sync_api import expect


def watch_the_default(page):
    """Record whether the page called preventDefault on the next contextmenu.

    The handler is on #board and the flag is read at the document, which the
    event reaches afterwards. Suppressing the browser's menu is the whole point
    of these menus, and nothing else on the page says whether it happened.
    """
    page.evaluate("""() => {
        window.__ctx = null;
        document.addEventListener('contextmenu', (e) => { window.__ctx = e.defaultPrevented; },
            {once: true});
    }""")


def right_click(page, locator=None, point=None):
    """Right-click at a point, always through the mouse.

    A locator is resolved to a point first rather than clicked directly:
    `locator.click(button="right")` goes through Playwright's own actionability
    checks, which on a card inside a transformed, scrolling canvas do not
    deliver the event the page's handler is listening for.
    """
    watch_the_default(page)
    if locator is not None:
        box = locator.bounding_box()
        assert box, "nothing to right-click"
        point = (box["x"] + box["width"] / 2, box["y"] + box["height"] / 2)
    page.mouse.click(point[0], point[1], button="right")
    page.wait_for_timeout(200)


def menu_items(page):
    return page.locator("#ctx-menu .ctx-item").all_inner_texts()


def empty_canvas(page):
    """A point on the diagram with nothing on it.

    Read from the page rather than guessed. The layout depends on the schema,
    so a guessed point lands on a card the moment either changes — and a point
    that misses every card can still be on an edge's invisible grab area, which
    opens the edge menu instead. `elementFromPoint` answers both questions at
    once, since it reports what the click will actually hit.
    """
    return page.evaluate("""() => {
        const board = document.getElementById('board').getBoundingClientRect();
        for (let y = board.top + 20; y < board.bottom - 20; y += 15) {
            for (let x = board.left + 20; x < board.right - 20; x += 15) {
                const at = document.elementFromPoint(x, y);
                if (at && !at.closest('.table') && !at.closest('.edge-hit')) return {x, y};
            }
        }
        return null;
    }""")


def test_the_canvas_menu_replaces_the_browsers(page):
    spot = empty_canvas(page)
    assert spot, "the diagram fills the board — no empty point to right-click"

    right_click(page, point=(spot["x"], spot["y"]))

    assert page.evaluate("() => window.__ctx") is True, "the browser's own menu was not suppressed"
    expect(page.locator("#ctx-menu")).to_be_visible()
    items = menu_items(page)
    assert "New table" in items, items
    assert "Fold every table" in items, items
    assert page.errors == [], f"console errors: {page.errors}"


def test_the_canvas_menu_folds_every_table(page):
    """An item runs its action, which is the only thing a menu is for."""
    spot = empty_canvas(page)
    before = page.evaluate("""() => document.querySelector('section.table').getBoundingClientRect().height""")

    right_click(page, point=(spot["x"], spot["y"]))
    # Exact, because "Unfold every table" contains it.
    page.get_by_role("menuitem", name="Fold every table", exact=True).click()
    page.wait_for_timeout(400)

    after = page.evaluate("""() => document.querySelector('section.table').getBoundingClientRect().height""")
    assert after < before, f"nothing folded: {before} to {after}"
    # The menu closes on the way out; a menu left open over the result is a
    # menu the next click dismisses instead of acting.
    expect(page.locator("#ctx-menu")).to_be_hidden()


def test_the_table_menu_names_the_table_it_is_on(page):
    card = page.locator("section.table").first
    name = card.get_attribute("data-table")

    right_click(page, locator=card.locator(".table-name"))

    assert page.evaluate("() => window.__ctx") is True
    items = menu_items(page)
    assert "Preview rows" in items, items
    assert "Edit columns" in items, items
    assert any("Drop this table" in i for i in items), items

    page.locator("#ctx-menu .ctx-item", has_text="Light up its relationships").click()
    page.wait_for_timeout(300)
    assert page.evaluate("() => app.focus") == name, "the menu lit up a different table"
    assert page.errors == [], f"console errors: {page.errors}"


def test_the_table_menu_marks_the_table_for_dropping(page):
    """The one irreversible item, which is why it lives in the menu rather than
    next to "+ column" on the card. It marks; it does not run anything."""
    card = page.locator("section.table").first
    name = card.get_attribute("data-table")

    right_click(page, locator=card.locator(".table-name"))
    page.locator("#ctx-menu .ctx-item", has_text="Drop this table").click()
    page.wait_for_timeout(300)

    pending = page.evaluate("() => app.pending")
    assert pending == [{"kind": "drop_table", "table": name}], pending
    expect(page.locator("#btn-changes")).to_be_visible()

    # Taking it back is the same item, which now says the opposite.
    right_click(page, locator=page.locator(f"section.table[data-table='{name}'] .table-name"))
    page.locator("#ctx-menu .ctx-item", has_text="Keep this table").click()
    page.wait_for_timeout(300)
    assert page.evaluate("() => app.pending") == []


def test_an_edge_has_its_own_menu(page):
    """A line is a hard target, and the menu is what it is for."""
    hit = page.locator("#edges .edge-hit").first
    box = hit.bounding_box()
    assert box, "no edge to right-click"

    right_click(page, point=(box["x"] + box["width"] / 2, box["y"] + box["height"] / 2))

    expect(page.locator("#ctx-menu")).to_be_visible()
    items = menu_items(page)
    assert any("Change what this relationship is" in i for i in items), items
    assert any(i.startswith("Light up ") for i in items), items
    assert any(i.startswith("Preview ") for i in items), items
    assert page.errors == [], f"console errors: {page.errors}"


def test_a_draft_has_no_menu(page):
    """A draft's actions are all on the card, and its table does not exist yet,
    so every item the table menu offers would be about nothing."""
    page.locator("#btn-new-table").click()
    draft = page.locator("section.table.draft").first
    expect(draft).to_be_visible()

    right_click(page, locator=draft.locator(".table-count"))

    expect(page.locator("#ctx-menu")).to_be_hidden()
    # And the browser keeps its own menu here, rather than the page eating the
    # click and offering nothing in its place.
    assert page.evaluate("() => window.__ctx") is False

    page.evaluate("() => { app.drafts = []; renderDiagram(); }")


def test_clicking_elsewhere_dismisses_the_menu(page):
    spot = empty_canvas(page)
    right_click(page, point=(spot["x"], spot["y"]))
    expect(page.locator("#ctx-menu")).to_be_visible()

    page.mouse.click(spot["x"] + 30, spot["y"] + 30)
    page.wait_for_timeout(200)
    expect(page.locator("#ctx-menu")).to_be_hidden()
