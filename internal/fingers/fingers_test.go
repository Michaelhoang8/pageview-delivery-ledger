package fingers

import (
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"
)

func stream(seed uint64, n int) []uint32 {
	random := rand.New(rand.NewPCG(seed, 1))
	zipf := rand.NewZipf(random, 1.2, 1, 5000)
	out := make([]uint32, n)
	for i := range out {
		out[i] = uint32(zipf.Uint64())
	}
	return out
}

func TestCountsAreNeverTooLowAndNeverOverTheLimit(t *testing.T) {
	for _, limit := range []int{1, 3, 10, 100} {
		truth, counter := map[uint32]uint64{}, NewCounter(limit)
		for _, id := range stream(uint64(limit), 40000) {
			truth[id]++
			counter.Add(id)
		}
		held := map[uint32]bool{}
		for _, f := range counter.Top(limit) {
			held[f.ID] = true
			if f.Count < truth[f.ID] || f.Count-f.Extra > truth[f.ID] {
				t.Fatalf("limit %d: %+v but really %d", limit, f, truth[f.ID])
			}
			if f.Count-truth[f.ID] > counter.Bound() {
				t.Fatalf("limit %d: %+v is over by more than %d", limit, f, counter.Bound())
			}
		}
		for id, count := range truth {
			if count > counter.Bound() && !held[id] {
				t.Fatalf("limit %d lost %d, seen %d times", limit, id, count)
			}
		}
	}
}

func TestItMatchesTheSlowWay(t *testing.T) {
	type slow struct {
		id           uint32
		count, extra uint64
	}
	var hands []slow
	counter := NewCounter(7)
	for _, id := range stream(5, 5000) {
		counter.Add(id)
		at := slices.IndexFunc(hands, func(s slow) bool { return s.id == id })
		switch {
		case at >= 0:
			hands[at].count++
		case len(hands) < 7:
			hands = append(hands, slow{id, 1, 0})
		default:
			small := 0
			for i := range hands {
				if hands[i].count < hands[small].count {
					small = i
				}
			}
			hands[small] = slow{id, hands[small].count + 1, hands[small].count}
		}
	}
	for _, f := range counter.Top(7) {
		if hands[f.slot] != (slow{f.ID, f.Count, f.Extra}) {
			t.Fatalf("finger %d holds %+v, slow way has %+v", f.slot, f, hands[f.slot])
		}
	}
}

func TestWithEnoughFingersItIsExact(t *testing.T) {
	counter := NewCounter(10)
	for _, id := range []uint32{3, 1, 3, 2, 3, 1} {
		counter.Add(id)
	}
	top := counter.Top(3)
	if top[0].ID != 3 || top[0].Count != 3 || top[1].ID != 1 || top[1].Count != 2 || top[2].Extra != 0 {
		t.Fatal(top)
	}
}

func TestCoinsGuessCloseAndIgnoreRepeats(t *testing.T) {
	for _, n := range []int{100, 5000, 300000} {
		coins := NewCoins(12)
		for i := range n {
			coins.Add(Mix(strconv.Itoa(i)))
		}
		first := coins.Guess()
		if off := math.Abs(first/float64(n) - 1); off > 0.05 {
			t.Fatalf("%d names, guessed %.0f", n, first)
		}
		for i := range n / 2 {
			coins.Add(Mix(strconv.Itoa(i)))
		}
		if coins.Guess() != first {
			t.Fatal("seeing a name twice changed the guess")
		}
	}
}
