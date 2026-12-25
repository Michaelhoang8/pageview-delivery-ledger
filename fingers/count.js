// The same two tricks as internal/fingers, for the page.

/** Space-Saving: keep `limit` counts. A new name takes over the smallest one. */
export class Counter {
  constructor(limit) {
    this.limit = limit;
    this.heap = []; // smallest count on top; ties go to the finger filled first
    this.where = new Map();
    this.total = 0;
  }

  less(i, j) {
    const a = this.heap[i], b = this.heap[j];
    return a.count < b.count || (a.count === b.count && a.slot < b.slot);
  }

  swap(i, j) {
    const h = this.heap;
    [h[i], h[j]] = [h[j], h[i]];
    this.where.set(h[i].id, i).set(h[j].id, j);
  }

  down(i) {
    for (;;) {
      let small = i;
      for (let c = 2 * i + 1; c <= 2 * i + 2 && c < this.heap.length; c++) if (this.less(c, small)) small = c;
      if (small === i) return;
      this.swap(i, small);
      i = small;
    }
  }

  up(i) {
    while (i > 0 && this.less(i, (i - 1) >> 1)) {
      this.swap(i, (i - 1) >> 1);
      i = (i - 1) >> 1;
    }
  }

  /** Count one more. Says which finger changed and whether it was taken over. */
  add(id) {
    this.total++;
    const at = this.where.get(id);
    if (at !== undefined) {
      const f = this.heap[at];
      f.count++;
      this.down(at);
      return { slot: f.slot, taken: false };
    }
    if (this.heap.length < this.limit) {
      const f = { id, count: 1, extra: 0, slot: this.heap.length };
      this.heap.push(f);
      this.where.set(id, f.slot);
      this.up(f.slot);
      return { slot: f.slot, taken: false };
    }
    const f = this.heap[0];
    this.where.delete(f.id);
    f.id = id;
    f.extra = f.count++;
    this.where.set(id, 0);
    this.down(0);
    return { slot: f.slot, taken: true };
  }

  top(n) {
    return [...this.heap].sort((a, b) => b.count - a.count || a.id - b.id).slice(0, n);
  }
}

const BIG = (1n << 64n) - 1n;

/** 64 coin flips for a name. The same name always gets the same flips. */
export function flips(name) {
  let h = 14695981039346656037n;
  for (const byte of new TextEncoder().encode(name)) h = ((h ^ BigInt(byte)) * 1099511628211n) & BIG;
  h ^= h >> 30n;
  h = (h * 0xbf58476d1ce4e5b9n) & BIG;
  h ^= h >> 27n;
  h = (h * 0x94d049bb133111ebn) & BIG;
  return (h ^ (h >> 31n)).toString(2).padStart(64, '0');
}

/** HyperLogLog: remember only the longest run of tails in each group. */
export class Coins {
  constructor(bits) {
    this.bits = bits;
    this.best = new Uint8Array(1 << bits);
  }

  add(name) {
    const f = flips(name), group = parseInt(f.slice(0, this.bits), 2);
    const one = f.indexOf('1', this.bits);
    const run = (one < 0 ? 64 : one) - this.bits + 1;
    this.best[group] = Math.max(this.best[group], run);
  }

  guess() {
    const m = this.best.length;
    let sum = 0, empty = 0;
    for (const run of this.best) {
      sum += 2 ** -run;
      empty += run === 0;
    }
    const fix = { 16: 0.673, 32: 0.697, 64: 0.709 }[m] ?? 0.7213 / (1 + 1.079 / m);
    const guess = (fix * m * m) / sum;
    return guess <= 2.5 * m && empty ? m * Math.log(m / empty) : guess;
  }
}
