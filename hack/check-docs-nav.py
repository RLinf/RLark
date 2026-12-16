#!/usr/bin/env python3

"""Fail when documentation pages and the MkDocs navigation drift apart.

``mkdocs build --strict`` only verifies that every page referenced by ``nav:``
exists. It never verifies the opposite direction, so a page that exists but is
missing from ``nav:`` builds cleanly while being unreachable from the published
site. This check closes that gap in both directions.

With ``docs_structure: folder`` the ``mkdocs-static-i18n`` plugin maps every
page under ``docs/zh/`` onto its English counterpart automatically, so a
Chinese page must not appear in ``nav:``. Chinese pages are therefore checked
against their English counterpart instead.
"""

import argparse
import os
import sys

import yaml


REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DEFAULT_CONFIG = os.path.join(REPO_ROOT, "apps", "rlark", "mkdocs.yml")

# Locale directory created by the ``mkdocs-static-i18n`` ``docs_structure:
# folder`` layout. Pages below it are mapped onto their English counterpart by
# the plugin and must never be listed in ``nav:``.
TRANSLATION_DIR = "zh"

# Pages that are deliberately absent from ``nav:``. Every entry must be a
# documentation-relative POSIX path mapped to the reason it is exempt. Do not
# use globs or regular expressions: an exemption that cannot be read as a
# single justified page is how orphan pages reappear.
NAV_EXEMPT_PAGES = {
    # (empty) Every page under apps/rlark/docs is currently reachable from
    # nav:. Add an entry here only together with the reason the page must stay
    # out of the published navigation.
}

# Translated pages that are allowed to exist without an English counterpart.
# Same rules as NAV_EXEMPT_PAGES: explicit paths and explicit reasons.
TRANSLATION_EXEMPT_PAGES = {
    # (empty) Every page under apps/rlark/docs/zh currently mirrors an English
    # page.
}


class _MkDocsLoader(yaml.SafeLoader):
    """SafeLoader that tolerates the custom tags used by MkDocs configs."""


def _ignore_unknown_tag(loader, tag_suffix, node):
    """Resolve ``!ENV`` and ``!!python/name:`` tags to a harmless placeholder.

    Exact-tag constructors registered on ``SafeLoader`` still win over this
    multi-constructor, so ordinary scalars, lists and mappings keep their
    normal types.
    """
    del loader, tag_suffix, node
    return None


_MkDocsLoader.add_multi_constructor("", _ignore_unknown_tag)


def _display(path):
    """Render a path relative to the repository root when it lives inside it."""
    absolute = os.path.abspath(path)
    relative = os.path.relpath(absolute, REPO_ROOT)
    if relative.startswith(os.pardir):
        return absolute
    return relative.replace(os.sep, "/")


def load_config(config_path):
    with open(config_path, encoding="utf-8") as config_file:
        return yaml.load(config_file, Loader=_MkDocsLoader) or {}


def collect_nav_pages(nav):
    """Return every documentation-relative Markdown path referenced by nav."""
    pages = set()
    pending = [nav]
    while pending:
        item = pending.pop()
        if isinstance(item, list):
            pending.extend(item)
        elif isinstance(item, dict):
            pending.extend(item.values())
        elif isinstance(item, str):
            if item.endswith(".md") and "://" not in item:
                pages.add(item.lstrip("/"))
    return pages


def collect_doc_pages(docs_dir):
    """Return every Markdown page under docs_dir, documentation-relative."""
    pages = set()
    for current_dir, _, filenames in os.walk(docs_dir):
        for filename in filenames:
            if not filename.endswith(".md"):
                continue
            absolute = os.path.join(current_dir, filename)
            relative = os.path.relpath(absolute, docs_dir)
            pages.add(relative.replace(os.sep, "/"))
    return pages


def check(config_path):
    config = load_config(config_path)
    config_dir = os.path.dirname(os.path.abspath(config_path))
    docs_dir = os.path.join(config_dir, config.get("docs_dir") or "docs")
    if not os.path.isdir(docs_dir):
        return ["docs_dir does not exist: {0}".format(docs_dir)]

    nav_pages = collect_nav_pages(config.get("nav") or [])
    doc_pages = collect_doc_pages(docs_dir)

    translation_prefix = TRANSLATION_DIR + "/"
    source_pages = set()
    translated_pages = set()
    for page in doc_pages:
        if page.startswith(translation_prefix):
            translated_pages.add(page)
        else:
            source_pages.add(page)

    problems = []

    orphans = source_pages - nav_pages - set(NAV_EXEMPT_PAGES)
    for page in sorted(orphans):
        problems.append(
            "{0}/{1} is not referenced by nav:. Add it to the nav: tree in {2}, "
            "or list it in NAV_EXEMPT_PAGES in {3} together with the reason it "
            "is exempt.".format(
                _display(docs_dir),
                page,
                _display(config_path),
                _display(__file__),
            )
        )

    for page in sorted(nav_pages - doc_pages):
        problems.append(
            "nav: references {0}/{1}, which does not exist. Create the page or "
            "remove the nav: entry in {2}.".format(
                _display(docs_dir),
                page,
                _display(config_path),
            )
        )

    for page in sorted(nav_pages & translated_pages):
        problems.append(
            "nav: references the translated page {0}/{1}. mkdocs-static-i18n "
            "maps {2}/ onto the English pages automatically, so remove the "
            "entry from {3}.".format(
                _display(docs_dir),
                page,
                TRANSLATION_DIR,
                _display(config_path),
            )
        )

    for page in sorted(translated_pages - set(TRANSLATION_EXEMPT_PAGES)):
        counterpart = page[len(translation_prefix):]
        if counterpart in source_pages:
            continue
        problems.append(
            "{0}/{1} has no English counterpart at {0}/{2}. mkdocs-static-i18n "
            "cannot publish it. Add the English page, delete the translation, "
            "or list it in TRANSLATION_EXEMPT_PAGES in {3} together with the "
            "reason it is exempt.".format(
                _display(docs_dir),
                page,
                counterpart,
                _display(__file__),
            )
        )

    for page in sorted(set(NAV_EXEMPT_PAGES) - source_pages):
        problems.append(
            "NAV_EXEMPT_PAGES lists {0}, which no longer exists. Remove the "
            "stale exemption.".format(page)
        )

    for page in sorted(set(TRANSLATION_EXEMPT_PAGES) - translated_pages):
        problems.append(
            "TRANSLATION_EXEMPT_PAGES lists {0}, which no longer exists. "
            "Remove the stale exemption.".format(page)
        )

    return problems


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--config",
        default=DEFAULT_CONFIG,
        help="MkDocs configuration file to check (default: %(default)s)",
    )
    args = parser.parse_args()

    problems = check(args.config)
    if problems:
        sys.stderr.write("ERROR: documentation navigation is out of sync.\n")
        for problem in problems:
            sys.stderr.write("  - {0}\n".format(problem))
        return 1

    print("[docs-nav] navigation and page set agree")
    return 0


if __name__ == "__main__":
    sys.exit(main())
