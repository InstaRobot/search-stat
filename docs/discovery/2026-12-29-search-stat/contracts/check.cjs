// Offline discovery checks. Ajv 8 with 2020-12 support.
const assert = require('node:assert/strict')
const Ajv = require('ajv/dist/2020')
const ajv = new Ajv({strict: false, allErrors: true})
const {tools} = require('./tools.json')
const {cases, invalid, synthetic} = require('./examples.json')
assert.equal(synthetic, true)
const registry = new Map()
for (const {name, inputSchema, outputSchema} of tools) {
  assert(!registry.has(name))
  assert(ajv.validateSchema(inputSchema))
  assert(ajv.validateSchema(outputSchema))
  registry.set(name, [ajv.compile(inputSchema), ajv.compile(outputSchema)])
}
assert.equal(registry.size, 6)
for (const [name, [input, output]] of registry) {
  const examples = cases.filter(x => x.tool === name)
  const negatives = invalid.filter(x => x.tool === name)
  assert(examples.some(x => x.result.status === 'ok'))
  assert(examples.some(x => x.result.status === 'error'))
  assert(negatives.length > 0)
  for (const row of negatives) assert(!input(row.arguments), name)
  for (const {arguments: args, result: r} of examples) {
    assert(input(args), name + ajv.errorsText(input.errors))
    assert(output(r), name + ajv.errorsText(output.errors))
    assert(!output({...r, status: 'partial', issues: []}))
    assert(!output({...r, usage: null}))
    assert.equal(args.market, r.market)
    const u = r.usage
    assert.equal(u.top + u.dynamics + u.distribution, u.paid_calls)
    assert.equal(2 * (u.top + u.dynamics) + 5 * u.distribution, u.estimated_kopecks)
    assert(u.estimated_kopecks <= (args.budget_kopecks ?? Infinity))
    assert.equal(u.remaining_kopecks, args.budget_kopecks == null ? null : args.budget_kopecks - u.estimated_kopecks)
    if (name === 'google_trending_now') assert.equal(u.paid_calls, 0)
    if (args.match === 'exact' && r.status === 'ok') {
      assert.deepEqual(r.rows.map(row => row.phrase), args.phrases)
      assert.equal(u.top, new Set(args.phrases).size)
      assert.equal(u.dynamics + u.rss, 0)
    }
    if (!r.rankings) continue
    if (r.coverage.rss_selected > 0) {
      assert(args.include_google_trends && u.rss === 1)
      assert(r.candidates.some(c => c.origins.some(o => o.kind === 'rss')))
      for (const c of r.candidates) {
        assert(c.origins.some(o => o.kind !== 'rss' && o.count === c.count_30d))
      }
    }
    const ids = new Set(r.candidates.map(c => c.id))
    assert.equal(ids.size, r.candidates.length)
    const group = c => ['trend_only', 'association_only'].find(label => c.reasons.includes(label))
    assert.equal(Boolean(r.trend_rankings), Boolean(args.include_google_trends))
    assert.equal(Boolean(r.association_rankings), Boolean(args.include_associations))
    for (const [lists, label] of [[r.rankings], [r.trend_rankings, 'trend_only'], [r.association_rankings, 'association_only']]) {
      const members = new Set(r.candidates.filter(c => group(c) === label).map(c => c.id))
      for (const ranking of Object.values(lists ?? {})) {
        assert(ranking.every(id => members.has(id)))
        assert.equal(new Set(ranking).size, ranking.length)
      }
    }
    for (const c of r.candidates) {
      assert.equal(group(c) === 'association_only', !c.origins.some(o => o.kind === 'results'))
      const max = Math.max(...r.candidates.filter(x => group(x) === group(c)).map(x => x.count_30d))
      const m = c.changes
      assert.equal(m.delta_previous, m.recent - m.previous)
      assert.equal(m.delta_year, m.recent - m.year_ago)
      assert.equal(m.previous_known, m.previous)
      assert.equal(m.change_pct, 100 * m.delta_previous / m.previous)
      assert.equal(m.yoy_pct, 100 * m.delta_year / m.year_ago)
      const v = Math.log1p(c.count_30d) / Math.log1p(max)
      const ratio = m.recent / (r.comparison === 'year_ago' ? m.year_ago : m.previous)
      const g = ratio ** 2 / (1 + ratio ** 2)
      assert.equal(c.score, Number((100 * (r.volume_weight * v + (1 - r.volume_weight) * g)).toFixed(2)))
    }
  }
}
assert([...cases, ...invalid].every(x => registry.has(x.tool)))
console.log('OK', tools.length * 2, 'schemas,', cases.length, 'vectors,', invalid.length, 'invalid inputs,', cases.length * 2, 'invalid outputs')
