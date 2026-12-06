export const meta = {
  name: 'nakama-review',
  description: 'Review a Nakama Go plugin change against the core context and active genre, then adversarially verify each finding',
  whenToUse: 'After implementing a server feature, or before merging a change to the Go plugin. args: { target?: "working tree" | "<git range>", focus?: "<feature or concern>" }',
  phases: [
    { title: 'Scope', detail: 'identify the change and the active context layers' },
    { title: 'Review', detail: 'one reviewer per lens' },
    { title: 'Verify', detail: 'a skeptic tries to refute each finding' },
  ],
}

const target = (args && args.target) || 'working tree'
const focus = (args && args.focus) || ''

const SCOPE_SCHEMA = {
  type: 'object',
  properties: {
    summary: { type: 'string', description: 'What the change does, in two or three sentences' },
    files: { type: 'array', items: { type: 'string' }, description: 'Changed non-vendor files' },
    genreDoc: { type: 'string', description: 'Path of the imported genre document, or empty if none' },
    gameDoc: { type: 'string', description: 'Path of the imported game document, or empty if none' },
    empty: { type: 'boolean', description: 'True if there is no change to review' },
  },
  required: ['summary', 'files', 'genreDoc', 'gameDoc', 'empty'],
}

const FINDINGS_SCHEMA = {
  type: 'object',
  properties: {
    findings: {
      type: 'array',
      items: {
        type: 'object',
        properties: {
          file: { type: 'string' },
          line: { type: 'integer' },
          severity: { type: 'string', enum: ['important', 'nit'] },
          rule: { type: 'string', description: 'The context rule or invariant violated, quoted or cited by section' },
          problem: { type: 'string' },
          failure: { type: 'string', description: 'Concrete inputs, timing, or sequence that produces wrong durable state, a crash, or an exploit' },
          fix: { type: 'string' },
        },
        required: ['file', 'line', 'severity', 'rule', 'problem', 'failure', 'fix'],
      },
    },
  },
  required: ['findings'],
}

const VERDICT_SCHEMA = {
  type: 'object',
  properties: {
    refuted: { type: 'boolean' },
    reason: { type: 'string' },
  },
  required: ['refuted', 'reason'],
}

phase('Scope')
const scope = await agent(
  `Identify the change to review. Target: ${target}.
For "working tree", use git status and git diff HEAD (and read untracked files); otherwise git diff <range>.
Ignore vendor/. Read CLAUDE.md's import chain to report which genre and game documents are active.
Do not run docker.`,
  { label: 'scope', phase: 'Scope', schema: SCOPE_SCHEMA, effort: 'low' },
)

if (!scope || scope.empty || scope.files.length === 0) {
  return { status: 'nothing_to_review', target }
}

const LENSES = [
  {
    key: 'runtime-storage',
    prompt: `Lens: runtime and storage correctness, per the core document's "Callbacks and the call boundary" and "Storage, wallets, and atomic commits" sections.
Check: identity from RUNTIME_CTX_USER_ID (never from payload); payload validation; runtime.NewError codes; every Register* error returned from InitModule;
each transition commits in ONE StorageWrite batch or MultiUpdate; version strategy per write ("" vs "*" vs read version); ErrStorageRejectedVersion handled with errors.Is and a bounded re-read retry;
no side effects (notifications, broadcasts) before the commit succeeds; wallet changes atomic with the storage they depend on.`,
  },
  {
    key: 'exposure',
    prompt: `Lens: client exposure and data leakage, per the core document's "Client API exposure" section and the active genre's exposure policy.
Check: server-owned records use PermissionWrite 0; a before-hook blocks direct client writes and deletes to every game collection the change introduces;
responses and notifications reveal only what the caller may see; server-to-server (no user ID) calls are allowed only where intended; match JoinAttempt does not trust client metadata.`,
  },
  {
    key: 'concurrency-time',
    prompt: `Lens: concurrency, retries, and time, per the core document's gotchas and "Background work and shutdown".
Check: two overlapping calls for the same player cannot both succeed where only one should; client retries after a lost response do not double-apply (receipts for spend and grant commands, as in internal/receipt and internal/deposit);
rule functions take now as a parameter and do not call the clock; no durable truth kept in package globals or match state;
background goroutines are started from InitModule, stopped via RegisterShutdown (only one shutdown function is kept, so a second registration replaces the first), and shutdown_grace_sec is set;
deferred work follows internal/duework (scheduled in the same commit as its cause, applied with its effect and the delete of its record in one commit, stale items discarded); work interrupted by a crash is recoverable.`,
  },
  {
    key: 'build-tests',
    prompt: `Lens: build, pins, and tests, per the core document's "Pinned versions", "Gotchas", and "What verification establishes".
Run: make check (gofmt, go vet, golangci-lint with .golangci.yml, go test) and report each failure as a finding with its output.
Also flag bare //nolint comments, //nolint without a reason, and edits to .golangci.yml that weaken it.
Check: go.mod's go line <= 1.27.3; nakama-common and protobuf pins unchanged unless the nakama-upgrade procedure was followed; vendor/ consistent with go.mod;
Dockerfile and local.yml still match what the code needs; pure rule functions have boundary tests. Do not run docker.`,
  },
]

if (scope.genreDoc) {
  LENSES.push({
    key: 'genre',
    prompt: `Lens: genre rules. Review against ${scope.genreDoc}${scope.gameDoc ? ` and the game decisions in ${scope.gameDoc}` : ''}.
Check every construct the change touches against that document's Records table, Mechanics table, and numbered Invariants, and cite the invariant by its number when a finding breaks one
(if the document has no numbered invariants, cite its section instead). Also check that each decision the change depends on is recorded in the game document, not assumed.
Also flag any tuning value or name that is not from the game document and is not marked as a placeholder.`,
  })
}

const reviewed = await pipeline(
  LENSES,
  (lens) => agent(
    `Review this Nakama Go plugin change through one lens only.
Change: ${scope.summary}
Files: ${scope.files.join(', ')}
${focus ? `Focus: ${focus}\n` : ''}
${lens.prompt}

Report only defects you can tie to a concrete failure scenario. Cite the rule. Prefer few, real findings over many speculative ones. Do not edit files. Do not run docker.`,
    { label: `review:${lens.key}`, phase: 'Review', schema: FINDINGS_SCHEMA, agentType: 'nakama-reviewer' },
  ),
  (result, lens) => parallel(((result && result.findings) || []).map((f) => () =>
    agent(
      `Try to refute this code review finding. Read the cited code and the surrounding call paths yourself.
Finding (${lens.key}, ${f.severity}) at ${f.file}:${f.line}
Rule: ${f.rule}
Problem: ${f.problem}
Claimed failure: ${f.failure}

Refute it if the failure cannot happen (guarded elsewhere, wrong reading of the API, unreachable), or if the cited rule does not apply.
Check Nakama API behavior against vendor/github.com/heroiclabs/nakama-common/runtime/runtime.go. If you are uncertain, set refuted=true. Do not edit files. Do not run docker.`,
      { label: `verify:${lens.key}:${f.file}:${f.line}`, phase: 'Verify', schema: VERDICT_SCHEMA },
    ).then((v) => ({ ...f, lens: lens.key, verdict: v })),
  )),
)

const all = reviewed.filter(Boolean).flat().filter(Boolean)
const confirmed = all.filter((f) => f.verdict && !f.verdict.refuted)
const refuted = all.filter((f) => !f.verdict || f.verdict.refuted)
confirmed.sort((a, b) => (a.severity === b.severity ? 0 : a.severity === 'important' ? -1 : 1))

log(`${confirmed.length} confirmed, ${refuted.length} refuted, lenses: ${LENSES.map((l) => l.key).join(', ')}`)

return {
  status: 'reviewed',
  target,
  summary: scope.summary,
  lenses: LENSES.map((l) => l.key),
  confirmed: confirmed.map(({ verdict, ...f }) => ({ ...f, verification: verdict.reason })),
  refutedCount: refuted.length,
}
