// Package fingers finds the most common things in a long stream while only
// remembering a few of them, and guesses how many different things went by.
package fingers

import (
	"cmp"
	"math"
	"math/bits"
	"slices"
)

// Finger holds one name and how often it seems to have come up. Extra is how
// much of Count may belong to whoever held the finger before.
type Finger struct {
	ID    uint32
	Count uint64
	Extra uint64
	slot  int
}

// Counter is the Space-Saving method of Metwally, Agrawal and El Abbadi. When a
// new name arrives and every finger is taken, the smallest count is handed over.
type Counter struct {
	limit int
	heap  []*Finger
	where map[uint32]int
	total uint64
}

func NewCounter(limit int) *Counter {
	return &Counter{limit: limit, where: make(map[uint32]int, limit)}
}

// The smallest count is on top. Ties go to the finger that was filled first.
func (c *Counter) less(i, j int) bool {
	a, b := c.heap[i], c.heap[j]
	return a.Count < b.Count || (a.Count == b.Count && a.slot < b.slot)
}

func (c *Counter) swap(i, j int) {
	c.heap[i], c.heap[j] = c.heap[j], c.heap[i]
	c.where[c.heap[i].ID], c.where[c.heap[j].ID] = i, j
}

func (c *Counter) down(i int) {
	for {
		small := i
		for child := 2*i + 1; child <= 2*i+2 && child < len(c.heap); child++ {
			if c.less(child, small) {
				small = child
			}
		}
		if small == i {
			return
		}
		c.swap(i, small)
		i = small
	}
}

func (c *Counter) up(i int) {
	for i > 0 && c.less(i, (i-1)/2) {
		c.swap(i, (i-1)/2)
		i = (i - 1) / 2
	}
}

// Add counts one more of a name.
func (c *Counter) Add(id uint32) {
	c.total++
	if at, ok := c.where[id]; ok {
		c.heap[at].Count++
		c.down(at)
		return
	}
	if len(c.heap) < c.limit {
		c.heap = append(c.heap, &Finger{ID: id, Count: 1, slot: len(c.heap)})
		c.where[id] = len(c.heap) - 1
		c.up(len(c.heap) - 1)
		return
	}
	top := c.heap[0]
	delete(c.where, top.ID)
	top.ID, top.Extra, top.Count = id, top.Count, top.Count+1
	c.where[id] = 0
	c.down(0)
}

// Top returns the biggest counts first. Ties go to the smaller ID.
func (c *Counter) Top(n int) []Finger {
	out := make([]Finger, len(c.heap))
	for i, f := range c.heap {
		out[i] = *f
	}
	slices.SortFunc(out, func(a, b Finger) int {
		if a.Count != b.Count {
			return cmp.Compare(b.Count, a.Count)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out[:min(n, len(out))]
}

// Bound is the most any count can be over: views so far divided by fingers.
func (c *Counter) Bound() uint64 { return c.total / uint64(c.limit) }

// Coins is HyperLogLog. Each name is turned into a fixed run of coin flips. The
// longer the best run of tails anyone has seen, the more names there must be.
type Coins struct {
	bits int
	best []uint8
}

func NewCoins(bits int) *Coins { return &Coins{bits: bits, best: make([]uint8, 1<<bits)} }

// Mix turns text into 64 fair-looking coin flips that are always the same.
func Mix(text string) uint64 {
	h := uint64(14695981039346656037)
	for i := range len(text) {
		h = (h ^ uint64(text[i])) * 1099511628211
	}
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 27
	h *= 0x94d049bb133111eb
	return h ^ h>>31
}

func (c *Coins) Add(flips uint64) {
	group := flips >> (64 - c.bits)
	run := uint8(bits.LeadingZeros64(flips<<c.bits|1<<(c.bits-1))) + 1
	c.best[group] = max(c.best[group], run)
}

// Guess is how many different names there probably were.
func (c *Coins) Guess() float64 {
	m := float64(len(c.best))
	sum, empty := 0.0, 0.0
	for _, run := range c.best {
		sum += math.Ldexp(1, -int(run))
		if run == 0 {
			empty++
		}
	}
	fix := 0.7213 / (1 + 1.079/m)
	switch len(c.best) {
	case 16:
		fix = 0.673
	case 32:
		fix = 0.697
	case 64:
		fix = 0.709
	}
	guess := fix * m * m / sum
	if guess <= 2.5*m && empty > 0 {
		return m * math.Log(m/empty)
	}
	return guess
}
