"""From core with pytest-playwright and Chromium: pytest -q scripts/test_dialog_errors.py"""

import subprocess

import pytest
from playwright.sync_api import expect


@pytest.fixture(scope="session")
def binary(tmp_path_factory):
    path = tmp_path_factory.mktemp("bin") / "keelterm"
    subprocess.run(["go", "build", "-tags", "sqlite", "-o", path, "."], check=True)
    return path


@pytest.fixture(params=[(360, 740), (390, 800)])
def gui(request, binary, tmp_path, page):
    width, height = request.param
    page.set_viewport_size({"width": width, "height": height})
    with subprocess.Popen(
        [binary, "--data", tmp_path, "--port", "0", "--no-open", "gui"],
        stderr=subprocess.PIPE, text=True,
    ) as server:
        try:
            for line in server.stderr:
                if line.startswith("GUI: "):
                    page.goto(line.split()[1])
                    break
            else:
                pytest.fail("GUI failed to start")
            expect(page.locator("#status")).to_contain_text("ONLINE")
            page.locator("#menu").click()
            yield page
        finally:
            server.terminate()


def check_error(page, message):
    error = page.get_by_role("dialog").get_by_role("alert")
    expect(error).to_contain_text(message)
    expect(error).to_be_in_viewport(ratio=1)
    expect(page.locator("#submit")).to_be_enabled()
    expect(page.locator("#submit")).to_be_in_viewport(ratio=1)
    expect(page.locator("#toast")).to_be_hidden()


def test_settings(gui):
    gui.locator("#settings").click()
    editor = gui.locator("#dialogBody textarea")
    original = editor.input_value()
    editor.fill("{bad JSON")
    gui.locator("#submit").click()
    check_error(gui, "JSON")
    gui.locator('[data-key="tools"]').click()
    check_error(gui, "JSON")
    expect(editor).to_have_value("{bad JSON")
    editor.fill(original)
    expect(gui.get_by_role("alert")).to_be_hidden()
    gui.locator("#submit").click()
    expect(gui.locator("#modal")).to_be_hidden()
    expect(gui.locator("#toast")).to_have_text("已保存")
    expect(gui.locator("#toast")).to_be_visible()


def test_working_directory(gui, tmp_path):
    gui.locator("#new").click()
    cwd = gui.get_by_placeholder("绝对路径")
    missing = str(tmp_path / "missing-directory")
    cwd.fill(missing)
    gui.locator("#submit").click()
    check_error(gui, "missing-directory")
    expect(cwd).to_have_value(missing)
    cwd.fill(str(tmp_path))
    gui.locator("#submit").click()
    expect(gui.locator("#modal")).to_be_hidden()
    expect(gui.locator("#title")).to_have_text("New session")
    expect(gui.locator("#toast")).to_be_hidden()
