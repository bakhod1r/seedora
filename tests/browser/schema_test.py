"""The schema editor's dialogs, in a real browser.

This is the surface that writes DDL, and it was the largest hole in the
coverage: `internal/ui` proves the endpoints and `tests/ui/` proves the
geometry, but nothing drove the gestures that decide which statements are sent
— sketching a table, dropping a column, reading the SQL, and pressing Cancel.

Every test here runs against `editable_server`, whose database exists to be
changed.
"""

import json
import urllib.request

from playwright.sync_api import expect


def tables(base):
    state = json.loads(urllib.request.urlopen(f"{base}/api/state").read())
    return {t["name"] for t in state["schema"]["tables"]}


def open_review(page):
    """Press the change bar and wait for the SQL to be rendered.

    The dialog opens before the server has answered — deliberately, so the
    person sees the gesture land — so waiting for it to be open is not enough.
    Apply stays disabled until the statements are there, which makes it the
    honest signal.
    """
    page.locator("#btn-changes").click()
    page.wait_for_selector("#schema-dialog[open]", timeout=5000)
    expect(page.locator("#schema-apply")).to_be_enabled(timeout=10000)


def test_a_sketched_table_is_created(editable_page, editable_server):
    """The whole editor in one gesture: sketch a table, read the SQL, apply it,
    and find it in the schema the server reports."""
    page = editable_page
    assert "widgets" not in tables(editable_server), "the test's table is already there"

    page.locator("#btn-new-table").click()
    draft = page.locator("section.table.draft").first
    expect(draft).to_be_visible()

    draft.locator(".draft-name").fill("widgets")
    draft.locator(".draft-name").dispatch_event("change")

    # A draft arrives with its key column; this is the one a person adds.
    page.locator("section.table.draft .table-foot button", has_text="+ column").click()
    name = page.locator("section.table.draft .col-edit-name").last
    name.fill("label")
    name.dispatch_event("input")

    changes = page.locator("#btn-changes")
    expect(changes).to_be_visible()
    expect(changes).to_have_text("1 change")

    open_review(page)
    sql = page.locator("#schema-sql").inner_text()
    assert 'CREATE TABLE "widgets"' in sql, sql
    assert "label" in sql, sql
    # The note is the promise the dialog makes, and on SQLite it is the
    # transactional one.
    assert "Nothing has been applied yet" in page.locator("#schema-note").inner_text()

    page.locator("#schema-apply").click()
    expect(page.locator("#schema-dialog")).not_to_be_visible(timeout=15000)

    assert "widgets" in tables(editable_server), "Apply did not create the table"
    expect(page.locator("section.table[data-table='widgets']")).to_be_visible()
    # It is a real table now, not a sketch: the draft card is gone and the
    # change bar has nothing left to offer.
    assert page.locator("section.table.draft").count() == 0
    expect(page.locator("#btn-changes")).to_be_hidden()
    assert page.errors == [], f"console errors: {page.errors}"


def test_cancel_applies_nothing(editable_page, editable_server):
    """Cancel is the reason the SQL is shown at all. It must leave the database
    untouched and the changes still pending, so the review can be reopened."""
    page = editable_page
    before = tables(editable_server)

    page.locator("#btn-new-table").click()
    draft = page.locator("section.table.draft").first
    draft.locator(".draft-name").fill("never_created")
    draft.locator(".draft-name").dispatch_event("change")

    open_review(page)
    assert 'CREATE TABLE "never_created"' in page.locator("#schema-sql").inner_text()

    page.locator("#schema-dialog button", has_text="Cancel").click()
    expect(page.locator("#schema-dialog")).not_to_be_visible()

    assert tables(editable_server) == before, "Cancel changed the schema"
    # The sketch survives: cancelling the review is not discarding the work.
    expect(page.locator("section.table[data-table='never_created']")).to_be_visible()
    expect(page.locator("#btn-changes")).to_be_visible()
    assert page.errors == [], f"console errors: {page.errors}"


def test_a_column_is_added_and_dropped_through_the_dialog(editable_page, editable_server):
    """Edit mode on an existing table, both of the changes it offers, and the
    SQL they render to. The drop is the one worth reading before it runs."""
    page = editable_page

    page.evaluate("() => { app.editing.add('tags'); renderDiagram(); }")
    card = page.locator("section.table[data-table='tags']")
    page.wait_for_timeout(300)

    card.locator(".table-foot button", has_text="+ column").click()
    name = card.locator(".col-edit-name").last
    name.fill("colour")
    name.dispatch_event("input")

    # The × on a column row marks it for dropping; it is a toggle, and the row
    # says so rather than disappearing. A column being added carries the same
    # button, and there it discards the row outright — so the one pressed here
    # is on a column the table already has.
    drop = card.locator(".col:not(.col-edit) .col-drop").last
    drop.click()
    page.wait_for_timeout(200)

    open_review(page)
    sql = page.locator("#schema-sql").inner_text()
    assert "ADD COLUMN" in sql and "colour" in sql, sql
    assert "DROP COLUMN" in sql, sql
    # One statement per element: a semicolon-joined pair is not something the
    # extended query protocol will run, which is a bug this project has had.
    assert all(s.count(";") <= 1 for s in sql.split("\n\n") if s.strip()), sql

    page.locator("#schema-dialog button", has_text="Cancel").click()
    assert page.errors == [], f"console errors: {page.errors}"


def test_dropping_a_column_can_be_taken_back(editable_page):
    """The × marks; pressing it again unmarks. Without that, the only way out
    of a misclick is a reload."""
    page = editable_page
    page.evaluate("() => { app.editing.add('tags'); renderDiagram(); }")
    card = page.locator("section.table[data-table='tags']")
    page.wait_for_timeout(300)

    drop = card.locator(".col:not(.col-edit) .col-drop").first
    drop.click()
    page.wait_for_timeout(150)
    assert page.evaluate("() => app.pending.filter(c => c.kind === 'drop_column').length") == 1

    card.locator(".col:not(.col-edit) .col-drop").first.click()
    page.wait_for_timeout(150)
    assert page.evaluate("() => app.pending.filter(c => c.kind === 'drop_column').length") == 0
    expect(page.locator("#btn-changes")).to_be_hidden()


def test_a_refused_change_says_why_and_keeps_the_dialog_open(editable_page):
    """A batch the server refuses must report every problem, not the first, and
    must not leave Apply pressable over an empty review."""
    page = editable_page
    page.evaluate("""() => {
        app.drafts.push({table: 'bad thing', columns: [
            {name: '1st', type: ''},
            {name: 'ghost_id', type: 'INTEGER', references: 'ghosts.id'},
        ]});
        renderDiagram();
    }""")

    page.locator("#btn-changes").click()
    page.wait_for_selector("#schema-dialog[open]")
    expect(page.locator("#schema-error")).to_be_visible(timeout=10000)

    problems = page.locator("#schema-error").inner_text()
    assert "ghosts" in problems, problems
    assert page.locator("#schema-sql").inner_text().strip() == "", "SQL was rendered for a refused batch"
    expect(page.locator("#schema-apply")).to_be_disabled()

    page.locator("#schema-dialog button", has_text="Cancel").click()
    page.evaluate("() => { app.drafts = []; renderDiagram(); }")


def test_importing_sql_becomes_drafts_and_opens_the_review(editable_page, editable_server):
    """A .sql file is not applied on import. It is parsed into drafts, the
    tables that already exist are dropped from the batch, and the same review
    dialog every other change goes through opens on it."""
    page = editable_page
    existing = tables(editable_server)

    page.locator("#btn-import").click()
    page.wait_for_selector("#import-dialog[open]")
    page.locator("#import-text").fill(
        "CREATE TABLE tags (id INTEGER PRIMARY KEY);\n"
        "CREATE TABLE gadgets (\n"
        "  id INTEGER PRIMARY KEY,\n"
        "  name TEXT NOT NULL\n"
        ");\n"
    )
    page.locator("#btn-do-import").click()

    page.wait_for_selector("#schema-dialog[open]", timeout=10000)
    expect(page.locator("#schema-apply")).to_be_enabled(timeout=10000)

    sql = page.locator("#schema-sql").inner_text()
    assert 'CREATE TABLE "gadgets"' in sql, sql
    # tags is already in this database. Re-creating it would fail, so it is not
    # in the batch at all.
    assert '"tags"' not in sql, sql

    drafts = page.evaluate("() => app.drafts.map(d => d.table)")
    assert drafts == ["gadgets"], drafts

    page.locator("#schema-dialog button", has_text="Cancel").click()
    assert tables(editable_server) == existing, "importing SQL changed the schema"
    assert page.errors == [], f"console errors: {page.errors}"
