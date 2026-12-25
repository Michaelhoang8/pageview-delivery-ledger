const R = JSON.parse(document.getElementById('data').textContent);
const $ = (id) => document.getElementById(id);
const say = (n) => n.toLocaleString('en');
const calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
const el = (tag, text, cls) => Object.assign(document.createElement(tag), { textContent: text, className: cls ?? '' });

// ---- the hands
const NS = 'http://www.w3.org/2000/svg';
const svg = (tag, attrs, parent) => {
  const node = document.createElementNS(NS, tag);
  for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, v);
  parent?.append(node);
  return node;
};
// Fingertip x and y, length and lean. Backs of the hands, so thumbs meet in the middle.
const SHAPE = [
  [78, 168, 300, -7],
  [170, 84, 360, -2],
  [266, 52, 390, 1],
  [362, 92, 350, 5],
  [540, 330, 260, 38],
];
const digits = [];
for (const side of [0, 1]) {
  const hand = svg('svg', { viewBox: '0 0 600 640', 'aria-hidden': 'true' });
  const mirror = (x) => (side ? 600 - x : x);
  const palm = side
    ? 'M529 400Q536 560 490 640H200L180 570Q212 490 224 390Z'
    : 'M71 400Q64 560 110 640H400L420 570Q388 490 376 390Z';
  const order = side ? [...SHAPE].reverse() : SHAPE;
  svg('path', { d: palm, fill: 'var(--hand)' }, hand);
  const back = svg('g', {}, hand);
  for (const [x, y, long, lean] of order) {
    const g = svg('g', { class: 'f', transform: `translate(${mirror(x)} ${y}) rotate(${side ? -lean : lean})` }, back);
    const move = svg('g', {}, g);
    svg('rect', { x: -43, y: -8, width: 86, height: long, rx: 43, fill: 'var(--hand)' }, move);
    svg('rect', { x: -32, y: 2, width: 64, height: 66, rx: 28, fill: 'var(--nail)' }, move);
    digits.push({
      g,
      n: svg('text', { y: 43, class: 'n' }, move),
      a: svg('text', { transform: 'translate(6 80) rotate(90)' }, move),
      b: svg('text', { transform: 'translate(-20 80) rotate(90)' }, move),
      room: long > 340 ? 24 : long > 280 ? 20 : 15,
    });
  }
  $('hands').append(hand);
}
const cut = (s, n) => (s.length > n ? s.slice(0, n - 1).trimEnd() + '…' : s);
function lines(name, room) {
  if (name.length <= room) return [name, ''];
  const at = name.lastIndexOf(' ', room);
  return at < 4 ? [cut(name, room), ''] : [name.slice(0, at), cut(name.slice(at + 1), room)];
}

let counter, at, truth, mode = 'stop', clock;
function reset() {
  counter = new Counter(10);
  truth = new Map();
  at = 0;
  for (const d of digits) d.n.textContent = d.a.textContent = d.b.textContent = '';
  $('say').replaceChildren(el('b', 'Hold up your hands.'), el('span', `${say(R.stream.length)} real page views are about to go by.`));
}
function draw(f) {
  const d = digits[f.slot], [a, b] = lines(R.names[f.id], d.room);
  d.n.textContent = say(f.count);
  d.n.classList.toggle('long', f.count > 999);
  d.a.textContent = a;
  d.b.textContent = b;
  d.a.setAttribute('transform', `translate(${b ? 6 : -7} 80) rotate(90)`);
}
function step() {
  const id = R.stream[at++];
  truth.set(id, (truth.get(id) ?? 0) + 1);
  return { id, ...counter.add(id) };
}
const kick = (slot, cls) => {
  if (calm) return;
  const { g } = digits[slot];
  g.classList.add(cls);
  g.getBoundingClientRect();
  requestAnimationFrame(() => requestAnimationFrame(() => g.classList.remove(cls)));
};
function status(last) {
  const best = [...truth].sort((a, b) => b[1] - a[1] || a[0] - b[0]).slice(0, 10).map((x) => x[0]);
  const right = counter.heap.filter((f) => best.includes(f.id)).length;
  $('say').replaceChildren(
    el('b', at >= R.stream.length ? 'That’s everyone.' : `Somebody read “${R.names[last.id]}”`),
    el('span', `${say(at)} views so far, ${say(truth.size)} different pages. ` + (at > 200 ? `${right || 'None'} of your 10 fingers ${right === 1 ? 'is' : 'are'} on a page that’s really in the top 10.` : '')),
  );
}
function go() {
  clearTimeout(clock);
  if (mode === 'stop') return;
  const slow = mode === 'slow';
  let last;
  const touched = new Map();
  for (let i = 0; i < (slow ? 1 : 60) && at < R.stream.length; i++) {
    last = step();
    touched.set(last.slot, last.taken || touched.get(last.slot));
  }
  if (last) {
    counter.heap.forEach(draw);
    if (slow) kick(last.slot, last.taken ? 'dip' : 'hop');
    else kick(last.slot, 'dip');
    status(last);
  }
  if (at >= R.stream.length) return press('stop');
  clock = setTimeout(go, slow ? 900 : 60);
}
function press(what) {
  if (what === 'again') {
    reset();
    what = 'slow';
  }
  if (what !== 'stop' && at >= R.stream.length) reset();
  mode = what;
  for (const b of $('speed').children) b.setAttribute('aria-pressed', b.dataset.speed === mode && mode !== 'stop');
  go();
}
$('speed').onclick = (e) => e.target.dataset.speed && press(e.target.dataset.speed);
reset();
press('slow');

// ---- more fingers
const worst = R.runs[0].top.reduce((a, b) => (b.true < a.true ? b : a)), enough = R.runs.find((r) => r.ten === 10);
$('lesson').textContent = `Over the whole night, ${say(R.views)} views of ${say(R.pages)} different pages, ten fingers get talked into nonsense: they claim “${worst.name}” was read ${say(worst.count)} times. It was ${say(worst.true)}. Grow some more and see when the list comes right.`;
function list(node, pages, good) {
  node.replaceChildren(
    ...pages.map((p) => {
      const li = el('li', '', good && (good.has(p.name) ? 'yes' : 'no'));
      li.append(el('span', p.name), el('b', say(p.count)));
      li.title = p.name;
      return li;
    }),
  );
}
const top = new Set(R.top.map((p) => p.name));
list($('real'), R.top);
$('fingers').max = R.runs.length - 1;
$('fingers').oninput = () => {
  const r = R.runs[$('fingers').value];
  $('how').textContent = `${say(r.counters)} fingers`;
  const exact = r.top.every((p, i) => p.name === R.top[i].name && p.count === p.true);
  $('verdict').textContent =
    (exact ? 'All ten right, and every count is exact. ' : `${r.ten || 'None'} of the ten ${r.ten === 1 ? 'is' : 'are'} right. `) +
    (r === enough ? `That’s one finger for every ${say(Math.round(R.pages / r.counters))} pages.` : `Any count here could be up to ${say(r.bound)} too high, but never too low.`);
  list($('guess'), r.top, top);
};
$('fingers').value = 2;
$('fingers').oninput();

// ---- coins
$('name').oninput = () => {
  const name = $('name').value.trim();
  if (!name) return $('row').replaceChildren(), ($('luck').textContent = 'Any name will do.');
  const f = flips(name).slice(0, 20), run = f.indexOf('1') < 0 ? 20 : f.indexOf('1');
  $('row').replaceChildren(...[...f].map((c, i) => el('i', c === '1' ? 'H' : 'T', (c === '1' ? '' : 't') + (i < run ? ' run' : i > run ? ' off' : ''))));
  $('luck').textContent = run
    ? `“${name}” starts with ${run} ${run === 1 ? 'tail' : 'tails'} in a row. About 1 page in ${say(2 ** run)} does that.`
    : `“${name}” starts with heads. Half of all pages do.`;
};
$('name').oninput();
$('bytes').max = R.coins.length - 1;
$('bytes').oninput = () => {
  const c = R.coins[$('bytes').value];
  $('size').textContent = `Guess: ${say(c.guess)} pages`;
  $('close').textContent = `The real answer is ${say(R.pages)}, so that’s ${Math.abs(c.off)}% ${c.off < 0 ? 'too low' : 'too high'}. One run of tails can get lucky, so this one splits the pages into ${say(c.bytes)} groups and remembers a run for each. That takes ${say(c.bytes)} bytes. The page names alone take ${Math.round(R.nameBytes / 1e6)} million.`;
};
$('bytes').value = 3;
$('bytes').oninput();

$('notes').innerHTML = `The views are real: English and French Wikipedia, 23:00 to 02:00 UTC on the night of 27 to 28 November 2026, phone and desktop added together, front pages and search left out. Published by the <a href="https://dumps.wikimedia.org/other/pageviews/readme.html">Wikimedia Foundation</a>, free for any use (CC0). They count views, not people, and only per hour, so the order here is shuffled. The hands run on the first ${say(R.stream.length)} views, minus some adult and upsetting titles; everything below them uses the full night. The finger trick is called Space-Saving and the coin trick is called HyperLogLog.`;
