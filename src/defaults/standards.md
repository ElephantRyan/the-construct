# Operator Standards

These are the judgment rules Operator applies when a worker asks a question. Each has an authority:
`may-rule` lets Operator answer alone (citing it), `propose` means Operator brings it to you as a recommendation, and `escalate` means it always comes to you. Only you change authority (`construct standards set OS-n <authority>`); new rules come from `construct promote`.

# Default standards

## OS-1 — Follow the codebase's existing pattern
authority: propose

When the codebase already solves the same problem one way, do it that way, even if another way is nicer.

**Why:** Consistency beats local elegance; reviewers and the next reader expect the established pattern.

## OS-2 — Smallest change that meets the ticket
authority: propose

Prefer the change that satisfies the ticket with the least new surface. Note follow-ups instead of doing them.

**Why:** Small lanes review faster, ship sooner and collide less.

## OS-3 — Name things like their neighbours
authority: propose

New names follow the conventions of the surrounding code (casing, prefixes, vocabulary).

**Why:** Naming drift is the most common review nit and the cheapest to avoid.

## OS-4 — Behavior changes come with tests
authority: propose

A change in behavior gets a test that would have failed before it, using the repo's existing test style.

**Why:** It proves the change and protects it.

## OS-5 — Prefer the reversible option
authority: propose

Between two acceptable options, choose the one that is easier to undo.

**Why:** Reversible mistakes are cheap.

## OS-6 — Precedent settles it
authority: propose

If an approved decision or documented team rule already answers the question, apply it and cite it.

**Why:** The same question shouldn't be decided twice.

## OS-7 — Security and access always escalate
authority: escalate

Anything touching authentication, authorization, secrets, or data exposure goes to the human.

**Why:** The cost of a wrong call is too high to delegate.

## OS-8 — Data changes always escalate
authority: escalate

Migrations, deletions, backfills and schema changes go to the human.

**Why:** Data mistakes are often irreversible.

## OS-9 — Contract changes always escalate
authority: escalate

Changes to public APIs, shared contracts, or user-visible behavior beyond the ticket go to the human.

**Why:** Other people depend on them.

# Learned standards
