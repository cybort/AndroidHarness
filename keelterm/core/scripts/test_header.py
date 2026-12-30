"""Layout-only regression. Requires Python Playwright and Chromium."""

import unittest
from pathlib import Path

from playwright.sync_api import sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"


class SessionHeaderTest(unittest.TestCase):
    def test_actions_fit(self):
        with sync_playwright() as playwright:
            browser = playwright.chromium.launch()
            page = browser.new_page()
            page.route("**/*", lambda route: route.abort())
            page.route("**/index.html", lambda route: route.fulfill(path=WEB / "index.html"))
            page.route("**/style.css", lambda route: route.fulfill(path=WEB / "style.css"))
            page.goto("http://localhost/index.html")
            page.eval_on_selector("#meta", "el => el.textContent = 'Default@1 · core · local'")
            for width, height in [(360, 740), (390, 800), (1280, 800)]:
                page.set_viewport_size({"width": width, "height": height})
                for title in ["Short", "W" * 187]:
                    with self.subTest(width=width, length=len(title)):
                        page.eval_on_selector("#title", "(el, t) => el.textContent = t", title)
                        self.assertTrue(page.locator("#title").is_visible())
                        reachable = page.eval_on_selector_all(".top .actions button", """buttons =>
                            buttons.filter(button => {
                                const r = button.getBoundingClientRect();
                                return r.left >= 0 && r.right <= innerWidth &&
                                    r.top >= 0 && r.bottom <= innerHeight &&
                                    document.elementFromPoint(r.x + r.width/2, r.y + r.height/2) === button;
                            }).map(button => button.id)
                        """)
                        self.assertCountEqual(reachable, [
                            "terminalBtn", "forkSession", "takeoverSession", "rename", "delete"
                        ])
                        self.assertTrue(page.evaluate(
                            "document.documentElement.scrollWidth <= document.documentElement.clientWidth"
                        ))
            browser.close()


if __name__ == "__main__":
    unittest.main()
