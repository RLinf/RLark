# Contributing

Follow the repository [`CONTRIBUTING.md`](https://github.com/RLinf/RLark/blob/main/CONTRIBUTING.md). Use Conventional Commits with a `Signed-off-by` trailer, add tests for behavior changes, and update both English and Chinese documentation for user-facing changes. Open an issue before large architectural work so the design can be discussed early.

## Documentation layering

Each fact has exactly one authoritative location; every other place links to it. Every page belongs to exactly one layer, and the layers below are exhaustive.

- **Overview** (`docs/index.md`, `docs/overview/**`) states positioning, the supported-capability matrix, and maturity. It carries navigation and scope only, no contracts and no procedures.
- **Concepts** (`docs/concepts.md`) states the vocabulary of resources and capabilities: what each noun means, which fields and states a reader must understand to use it, and how the nouns relate. It is organized one entry per concept and carries no component topology, no cross-component data flow, and no executable commands.
- **Architecture** (`docs/architecture.md`) states component topology and the contracts between components. Each component entry answers five questions -- what it is, what it does, where its responsibility ends, who it interacts with, and where to read further (package README, guide, or reference) -- and stops there. It carries no detailed call sequences, no internal state machines, no technology comparisons, no compatibility handling, no per-concept field catalogues, no inline `*.go` paths, no inline environment-variable semantics, no inline port numbers, and no root cause of a single defect. Architecture diagrams show components, resources, responsibilities, and interaction direction only; they contain no internal function names, no full request payloads, no concrete ports, no backoff parameters, and no step-by-step authentication flows.
- **Design principles** (`docs/developer-guide/design-principles.md`) states the rules new code must satisfy and the rationale for each. Numbered rules and the procedure for applying a rule belong here; component descriptions do not.
- **Package READMEs** (`apps/rlark/pkg/**/README.md`) carry implementation detail -- mechanisms, concrete interaction contracts, design choices with their trade-offs, limitations, and failure/recovery behavior -- using the sections Scope, Package map, Interactions and contracts, Key mechanisms, Design choices, Failure and recovery, Dependency direction, and Adding or changing an implementation (which includes the tests to run); a section that does not apply is omitted. A mechanism spanning several packages is documented in the nearest common parent package that fully owns it; child packages describe only their own part and link to it. The English README.md is authoritative; the Chinese `README.zh-CN.md` beside it states its scope and links to the English page -- it may be a summary or a full translation, but must not describe a different contract.
- **Administrator guide** (`docs/admin-guide/**`, `docs/deployment.md`) states operational consequences and the procedures that produce them: what an operator observes, decides, runs, and recovers from. Implementation mechanism belongs in the package README, which this layer links to instead of restating.
- **User documentation** (`docs/quickstart.md`, `docs/user-guide/**`) states what a user can execute.
- **Reference** (`docs/api/**`, `docs/reference/**`) carries contracts a reader looks up rather than reads end to end. The authoritative artifact -- `docs/api/swagger.yaml`, the generated `docs/reference/crd.md`, and the CLI and configuration tables -- is the source of truth; a reference page groups and links it and records only the contracts it cannot express.
- **Contributor guide** (the remaining `docs/developer-guide/**` pages) carries how to build, test, debug, and extend the project locally. Procedures belong here; component contracts do not.

Content placement follows three rules. A passage that serves two layers is split between them, not kept whole in one layer; an externally visible contract stays in its reference page even when it is very specific. Moving content down a layer always includes migrating the content, slimming the original location, adding an entry link from the upper layer, and handling old links, without losing limitations, compatibility notes, security warnings, or failure/recovery guidance. Pages distinguish current implementation, preview capability, planned capability, and target principle, and avoid unverified absolute claims.

Write in **state-form language** that describes current behavior. Do not use change-form language: no MR/PR numbers, no self-referential notes such as "corrects previously stale documentation", no lists of specific test function names, and no "previously … now …" comparisons.

## Bilingual policy by layer

- **User-facing pages** (`quickstart.md`, `user-guide/**`, `admin-guide/**`, `api/**`, `index.md`, `overview/**`, `architecture.md`, `concepts.md`) are fully equivalent in English and Chinese.
- **Deep developer pages** (`developer-guide/runtime-provider.md`, `developer-guide/api-conventions.md`, `developer-guide/design-principles.md`, `reference/crd.md`) keep the English page authoritative; the Chinese page is a summary that states the scope, key conclusions, and capability boundaries, and links to the English page.
- Package READMEs keep the English README.md authoritative; the Chinese `README.zh-CN.md` beside it states its scope and links to the English page, and may be a summary or a full translation, but must not describe a different contract.

## Links and anchors

- Link from the docs tree to files outside it with the absolute URL `https://github.com/RLinf/RLark/blob/main/...`; relative paths break `mkdocs build --strict`.
- Chinese pages use in-site links without a fragment, because MkDocs slugification drops non-ASCII characters and anchors generated from Chinese headings are unusable.
- Every new `docs/**/*.md` page must be added to `nav:` in `apps/rlark/mkdocs.yml`, with a matching `nav_translations:` entry.
- `make check-docs-nav` fails when a page exists but no `nav:` entry reaches it, when a `nav:` entry reaches no page, or when a Chinese page has no English counterpart. `mkdocs build --strict` only checks the second case, so run both. A page may stay out of `nav:` only through an explicit, justified entry in `NAV_EXEMPT_PAGES` in `hack/check-docs-nav.py`.
