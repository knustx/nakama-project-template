export const meta = {
  name: 'nakama-build',
  description: 'Plan, implement, check, and review a Nakama Go plugin feature using the project context and skills',
  whenToUse: 'Implementing a server feature end to end. args: { feature: "<what to build>", decisions?: "<answers to open questions from an earlier run>" }. Returns needs_decisions when the plan depends on choices only the user can make.',
  phases: [
    { title: 'Plan', detail: 'feature contract, records, rules, tests, and open decisions' },
    { title: 'Critique', detail: 'check the plan against core and genre rules' },
    { title: 'Implement', detail: 'write code and tests by following the listed skills' },
    { title: 'Check', detail: 'make check; fix until green' },
    { title: 'Review', detail: 'nakama-review workflow' },
    { title: 'Fix', detail: 'resolve confirmed important findings' },
  ],
}

const feature = args && args.feature
if (!feature) {
  return { status: 'error', message: 'args.feature is required: describe the feature to build' }
}
const decisions = (args && args.decisions) || ''

const PLAN_SCHEMA = {
  type: 'object',
  properties: {
    summary: { type: 'string' },
    skills: { type: 'array', items: { type: 'string' }, description: 'Project skills that apply, e.g. nakama-feature, plus any genre skill the active genre document lists' },
    contract: { type: 'string', description: 'RPC IDs, hooks or events, request and response shapes, caller rules, error codes, notification codes' },
    records: { type: 'string', description: 'Each collection/key/owner, permissions, version strategy, and what commits together' },
    rules: { type: 'string', description: 'Pure rule functions with their signatures and invariants' },
    tests: { type: 'string', description: 'Boundary test cases' },
    files: { type: 'array', items: { type: 'string' } },
    branch: { type: 'string', description: 'feature/<short-name> branch for this work' },
    gameDocUpdates: { type: 'string', description: 'Decisions to record in the game document, or empty' },
    openDecisions: {
      type: 'array',
      items: {
        type: 'object',
        properties: {
          question: { type: 'string' },
          options: { type: 'string' },
          recommendation: { type: 'string' },
          blocking: { type: 'boolean', description: 'True if implementing without the answer would mean inventing game design or an irreversible structure' },
        },
        required: ['question', 'options', 'recommendation', 'blocking'],
      },
    },
  },
  required: ['summary', 'skills', 'contract', 'records', 'rules', 'tests', 'files', 'branch', 'gameDocUpdates', 'openDecisions'],
}

const CRITIQUE_SCHEMA = {
  type: 'object',
  properties: {
    mustFix: { type: 'array', items: { type: 'string' }, description: 'Plan defects that would violate a core or genre rule' },
    newBlockingDecisions: { type: 'array', items: { type: 'string' } },
  },
  required: ['mustFix', 'newBlockingDecisions'],
}

const CHECK_SCHEMA = {
  type: 'object',
  properties: {
    pass: { type: 'boolean' },
    output: { type: 'string', description: 'Relevant failure output, trimmed' },
  },
  required: ['pass', 'output'],
}

phase('Plan')
const plan = await agent(
  `Plan this Nakama Go plugin feature: ${feature}
${decisions ? `The user already decided: ${decisions}\n` : ''}
Read the game document if CLAUDE.md imports one, and the existing code it touches. List the applicable skills in .claude/skills/ and read them.
Produce the contract, records, rules, and tests the nakama-feature skill requires, plus any genre skill's requirements.
Anything the context leaves to the title (names, numbers, formulas, policies) and the game document does not settle is an open decision.
Mark it blocking unless a clearly labelled placeholder is harmless. Do not edit files. Do not run docker.`,
  { label: 'plan', phase: 'Plan', schema: PLAN_SCHEMA },
)
if (!plan) return { status: 'error', message: 'planning agent failed' }

const blocking = plan.openDecisions.filter((d) => d.blocking)
if (blocking.length) {
  return { status: 'needs_decisions', decisions: blocking, plan }
}

phase('Critique')
const critique = await agent(
  `Critique this implementation plan against the core document and the active genre document (both loaded via CLAUDE.md) and the listed skills' checklists.
Plan:
${JSON.stringify(plan, null, 2)}
Flag only defects that would break a stated rule: non-atomic transitions, missing version checks or receipts, client-writable game state, clock inside rules,
unhandled concurrency, missing exposure hooks, invented tuning. Also flag decisions that are really the user's. Do not edit files.`,
  { label: 'critique', phase: 'Critique', schema: CRITIQUE_SCHEMA, effort: 'high' },
)
if (critique && critique.newBlockingDecisions.length) {
  return { status: 'needs_decisions', decisions: critique.newBlockingDecisions.map((q) => ({ question: q, blocking: true })), plan }
}

phase('Implement')
await agent(
  `Implement this plan in the repository.
First, if the current git branch is master, create and switch to ${plan.branch}. Never commit; leave changes in the working tree.
${JSON.stringify(plan, null, 2)}
${critique && critique.mustFix.length ? `The plan review requires these corrections:\n- ${critique.mustFix.join('\n- ')}\n` : ''}
Follow each listed skill's procedure (invoke it with the Skill tool or read .claude/skills/<name>/SKILL.md) and meet its "Done means" checklist.
Write the boundary tests. Record the plan's gameDocUpdates in the game document if one is imported.
Run make check before finishing and fix what it reports (lint findings in code; //nolint only per the engineering rule). Do not run docker. Return a short list of files changed.`,
  { label: 'implement', phase: 'Implement' },
)

phase('Check')
let check = null
for (let round = 1; round <= 3; round++) {
  check = await agent(
    `Run make check from the repository root. Report pass=true only if it exits 0; otherwise put the failing output in output. Do not edit files. Do not run docker.`,
    { label: `check:${round}`, phase: 'Check', schema: CHECK_SCHEMA, effort: 'low' },
  )
  if (!check || check.pass) break
  if (round === 3) break
  await agent(
    `Fix these failures without weakening tests, the feature's rules, or .golangci.yml:
${check.output}
Do not run docker.`,
    { label: `check-fix:${round}`, phase: 'Check' },
  )
}
if (!check || !check.pass) {
  return { status: 'checks_failing', plan, check }
}

phase('Review')
let review = null
try {
  review = await workflow('nakama-review', { target: 'working tree', focus: feature })
} catch (e) {
  log(`nakama-review could not run: ${e && e.message}`)
}

const important = ((review && review.confirmed) || []).filter((f) => f.severity === 'important')
let finalCheck = check
if (important.length) {
  phase('Fix')
  await agent(
    `Fix these confirmed review findings, then rerun make check:
${important.map((f) => `- ${f.file}:${f.line} [${f.lens}] ${f.problem} — fix: ${f.fix}`).join('\n')}
Do not run docker.`,
    { label: 'fix-findings', phase: 'Fix' },
  )
  finalCheck = await agent(
    `Run make check and report pass=true only if it exits 0. Do not edit files.`,
    { label: 'check:final', phase: 'Fix', schema: CHECK_SCHEMA, effort: 'low' },
  )
}

return {
  status: finalCheck && finalCheck.pass ? 'implemented' : 'checks_failing',
  summary: plan.summary,
  files: plan.files,
  nonBlockingDecisions: plan.openDecisions.filter((d) => !d.blocking),
  reviewFindingsFixed: important.length,
  remainingNits: ((review && review.confirmed) || []).filter((f) => f.severity !== 'important'),
  reviewRan: Boolean(review),
  branch: plan.branch,
  verification: 'make check only; runtime verification needs /nakama-verify',
  next: 'review the diff, then /land to commit, push, open the PR, wait for CI, and squash-merge',
}
