import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { Coins, Counter, flips } from './count.js';

const read = (name) => readFileSync(new URL(name, import.meta.url), 'utf8');
const R = JSON.parse(read('results.json'));

test('the page counts exactly like the Go program', () => {
  const truth = new Map();
  for (const id of R.stream) truth.set(id, (truth.get(id) ?? 0) + 1);
  for (const check of R.checks) {
    const c = new Counter(check.counters);
    for (const id of R.stream) c.add(id);
    const top = c.top(10).map((f) => ({ name: R.names[f.id], count: f.count, true: truth.get(f.id) }));
    assert.deepEqual(top, check.top);
  }
});

test('a count is never too low, and never over by more than the limit', () => {
  for (const run of [...R.runs, ...R.checks])
    for (const p of run.top) assert.ok(p.count >= p.true && p.count - p.true <= run.bound);
});

test('3,000 fingers get the top ten exactly right', () => {
  const run = R.runs.find((r) => r.counters === 3000);
  assert.deepEqual(run.top, R.top);
  assert.equal(run.ten, 10);
});

test('coin flips are fixed, fair and ignore repeats', () => {
  assert.equal(flips('Pellagra'), flips('Pellagra'));
  const coins = new Coins(10);
  let ones = 0;
  for (let i = 0; i < 20000; i++) {
    coins.add(`page ${i}`);
    if (i < 500) ones += [...flips(`page ${i}`)].filter((c) => c === '1').length;
  }
  assert.ok(Math.abs(ones / 32000 - 0.5) < 0.02);
  const guess = coins.guess();
  assert.ok(Math.abs(guess / 20000 - 1) < 0.1);
  for (let i = 0; i < 5000; i++) coins.add(`page ${i}`);
  assert.equal(coins.guess(), guess);
});

test('flips match the Go program', () => {
  // Printed by fingers.Mix in Go.
  assert.equal(BigInt('0b' + flips('Bronson_Reed')), 8957674709663581275n);
});

test('the committed page is current', () => {
  const before = read('index.html');
  execFileSync(process.execPath, [new URL('build.mjs', import.meta.url).pathname.replace(/^\/([A-Z]:)/, '$1')]);
  assert.equal(read('index.html'), before);
});
