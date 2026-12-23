# The Construct

A command-line tool that runs a team of Claude Code agents across your git repos. You talk to one of them, **Operator**. Operator splits work into **lanes**. Each lane is one ticket worked by one **worker** on one branch, in its own **pod** (a git worktree that belongs to that lane only). Workers ask Operator when they're blocked, Operator answers within the authority you've given it or asks you, and nothing is pushed until Operator ships it as a draft PR.

All the rules live in the program, not in prompts. Workers can't push, can't open PRs, and can't write outside their pod. Operator can't answer on its own without citing a standard you've approved. Nothing that changes how the system behaves takes effect until you approve it. The guards are there to catch honest mistakes and "I'll just use the shell" shortcuts. They are not a security sandbox.

It runs on Windows, macOS and Linux, and everything it knows about a particular job lives in one folder, so you can take the binary from job to job.

## Install

You need Go 1.24+, git, [Claude Code](https://claude.com/claude-code) and, for shipping and PR reviews, the GitHub CLI (`gh`). On Windows, Claude Code already requires Git for Windows, which the Construct uses too.

```sh
go run ./tools/build        # builds bin/construct and the `operator` command
```

Put `bin/` on your PATH. The Construct keeps its state in `$CONSTRUCT_HOME`, which defaults to `~/construct`.

## Day one at a new job

```sh
cd ~/work                   # the folder that holds your clones
construct setup --agent     # a setup agent reads your repos and builds a plan
construct setup plan        # review it: every item says which file it came from
construct setup apply       # nothing changes until you run this
operator                    # start talking to Operator
```

Setup looks for what the team already has: `CLAUDE.md` and `AGENTS.md` files, contributing and style guides, CI workflows, Makefiles and package scripts, PR templates, decision records, and your existing Claude skills and agents. It turns them into a plan made of repos, a pod count, CI checks, conventions, standards, skill assignments and reviewer roles, and each item names its source file. Use `--only` or `--except` with item ids to apply just part of the plan. If you'd rather answer questions, `construct setup` runs a wizard, and its defaults come from the same scan. Running `operator` before any setup offers both.

## How work flows

1. You give Operator a ticket or an epic. It proposes a plan of lanes and waits for your approval.
2. `construct lane new` leases a pod and creates the branch, and `construct lane start` launches a worker in it.
3. Workers `ask` when the answer depends on intent. Operator answers by citing a standard or decision, or brings the question to you.
4. Decisions that affect other lanes are delivered to them. Each worker must `ack` every decision before it can finish.
5. When a worker marks its lane `in-review`, Operator runs reviewers (`construct review`) and the repo's checks (`construct ci`), then ships the lane as a draft PR (`construct ship`).
6. If a closed lane's pod still has unsaved or unpushed work, the pod is set aside and flagged rather than deleted.

`construct status` shows everything in flight, and `construct help` lists every command and who may run it.

## What ships vs. what's yours

**Ships with the tool, built into the binary:**
- the role prompts: operator, worker, setup, smith, security, standards, review-pr and ci
- the starting templates for your policy and standards

**Yours, in `$CONSTRUCT_HOME`:**

| File or folder | What it holds |
|---|---|
| `config.json` | your settings |
| `fields/repos.conf` | your repos |
| `operator/policy.md` | your policy, which you edit freely |
| `operator/standards.md` | your judgment rules and their authority |
| `operator/conventions.md` | one-line rules for some or all agents |
| `agents/` | extra reviewer roles you've approved |
| `state/` | the runtime record |

Every change to your files goes through a proposal you approve (`construct proposals`, `construct approve p-N`), apart from edits you make by hand to your own policy.

## Development

```sh
go test ./...                                  # unit tests plus the end-to-end scenario harness
GOOS=linux go vet ./... && GOOS=darwin go vet ./... && GOOS=windows go vet ./...
```

The tests never call the real `claude` or `gh`. They build a small stub program and put it first on PATH. SPEC.md is the full specification, and DECISIONS.md records where the build had to interpret it.

## License

MIT. See [LICENSE](LICENSE).
