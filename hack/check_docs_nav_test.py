#!/usr/bin/env python3

"""Tests for hack/check-docs-nav.py."""

import os
import shutil
import subprocess
import sys
import tempfile
import textwrap
import unittest


HACK_DIR = os.path.dirname(os.path.abspath(__file__))
CHECKER = os.path.join(HACK_DIR, "check-docs-nav.py")

CONFIG_TEMPLATE = textwrap.dedent(
    """\
    site_name: Fixture
    site_url: !ENV READTHEDOCS_CANONICAL_URL
    plugins:
      - i18n:
          docs_structure: folder
          languages:
            - locale: en
              default: true
            - locale: zh
    nav:
      - Overview: index.md
    markdown_extensions:
      - pymdownx.superfences:
          custom_fences:
            - name: mermaid
              class: mermaid
              format: !!python/name:pymdownx.superfences.fence_code_format
    """
)


class CheckDocsNavTest(unittest.TestCase):
    def setUp(self):
        self.workdir = tempfile.mkdtemp(prefix="docs-nav-")
        self.addCleanup(shutil.rmtree, self.workdir, True)

        docs_dir = os.path.join(self.workdir, "docs")
        os.makedirs(os.path.join(docs_dir, "zh"))
        for relative in ("index.md", "orphan.md", "zh/index.md", "zh/orphan.md"):
            with open(os.path.join(docs_dir, relative), "w", encoding="utf-8") as page:
                page.write("# fixture\n")

        self.config_path = os.path.join(self.workdir, "mkdocs.yml")
        with open(self.config_path, "w", encoding="utf-8") as config:
            config.write(CONFIG_TEMPLATE)

    def doc_path(self, relative):
        """Path of a fixture page as the checker reports it."""
        return os.path.join(self.workdir, "docs", *relative.split("/"))

    def run_checker(self, exempt_pages=None):
        """Run the checker, optionally pre-seeding the exemption list."""
        checker = CHECKER
        if exempt_pages:
            checker = os.path.join(self.workdir, "check-docs-nav.py")
            with open(CHECKER, encoding="utf-8") as source:
                content = source.read()
            entries = "".join(
                '    "{0}": "{1}",\n'.format(page, reason)
                for page, reason in exempt_pages.items()
            )
            content = content.replace(
                "NAV_EXEMPT_PAGES = {\n",
                "NAV_EXEMPT_PAGES = {\n" + entries,
                1,
            )
            with open(checker, "w", encoding="utf-8") as target:
                target.write(content)

        return subprocess.run(
            [sys.executable, checker, "--config", self.config_path],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            universal_newlines=True,
        )

    def test_orphan_page_fails(self):
        result = self.run_checker()
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn(
            "{0} is not referenced by nav:".format(self.doc_path("orphan.md")),
            result.stderr,
        )
        # The translated orphan has an English counterpart, so it must not be
        # reported even though it never appears in nav:.
        self.assertNotIn("zh/orphan.md", result.stderr)
        self.assertNotIn("zh/index.md", result.stderr)

    def test_exempt_page_passes(self):
        result = self.run_checker({"orphan.md": "fixture exemption"})
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_translated_page_without_counterpart_fails(self):
        os.remove(os.path.join(self.workdir, "docs", "orphan.md"))
        result = self.run_checker()
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn(
            "{0} has no English counterpart".format(self.doc_path("zh/orphan.md")),
            result.stderr,
        )

    def test_missing_nav_target_fails(self):
        os.remove(os.path.join(self.workdir, "docs", "index.md"))
        os.remove(os.path.join(self.workdir, "docs", "zh", "index.md"))
        result = self.run_checker()
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn(
            "nav: references {0}, which does not exist".format(
                self.doc_path("index.md")
            ),
            result.stderr,
        )

    def test_repository_configuration_is_in_sync(self):
        result = subprocess.run(
            [sys.executable, CHECKER],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            universal_newlines=True,
        )
        self.assertEqual(result.returncode, 0, result.stderr)


if __name__ == "__main__":
    unittest.main()
