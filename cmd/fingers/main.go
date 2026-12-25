// Command fingers counts a night of Wikipedia reading with very little memory
// and writes down how well it went.
//
//	go run ./cmd/fingers
package main

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"flag"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Michaelhoang8/pageview-delivery-ledger/internal/fingers"
)

const sample = 20000

// Pages that aren't articles, in English and French.
var skip = []string{"Special:", "Wikipedia:", "Portal:", "File:", "Category:", "User:", "Help:", "Talk:", "Template:", "Module:", "MediaWiki:", "Draft:", "Spécial:", "Wikipédia:", "Portail:", "Fichier:", "Catégorie:", "Utilisateur:", "Aide:", "Discussion:", "Modèle:"}

// Kept out of the animated hands, which show whatever goes by. Every total still counts them.
var hide = []string{"sex", "porn", "xxx", "penis", "vagin", "vulva", "clitor", "ejaculat", "masturb", "orgasm", "erotic", "érotique", "nude", "nudity", "naked", "fetish", "bdsm", "breast", "genital", "incest", "rape", "hentai", "prostitu", "fellat", "cunni", "virgin", "suicid", "murder", "killing", "genocid", "holocaust", "nazi", "hitler", "zionis", "massacre", "epstein", "terror", "killer", "nipple", "bondage", "buttock", "condom", "copulat"}

func hidden(name string) bool {
	name = strings.ToLower(name)
	return slices.ContainsFunc(hide, func(w string) bool { return strings.Contains(name, w) })
}

func article(title string) bool {
	if title == "Main_Page" || title == "" {
		return false
	}
	first := title[0]
	if !(first >= '0' && first <= '9' || first >= 'A' && first <= 'Z' || first >= 'a' && first <= 'z' || first >= 0x80) {
		return false
	}
	return !slices.ContainsFunc(skip, func(p string) bool { return strings.HasPrefix(title, p) })
}

type page struct {
	Name  string `json:"name"`
	Count uint64 `json:"count"`
	True  uint64 `json:"true"`
}
type run struct {
	Counters int    `json:"counters"`
	Ten      int    `json:"ten"`     // of the real top 10, how many it listed
	Hundred  int    `json:"hundred"` // and of the real top 100
	Bound    uint64 `json:"bound"`
	Top      []page `json:"top"`
}
type guess struct {
	Bytes int     `json:"bytes"`
	Guess uint64  `json:"guess"`
	Off   float64 `json:"off"`
}
type report struct {
	Views     int      `json:"views"`
	Pages     int      `json:"pages"`
	NameBytes int      `json:"nameBytes"`
	Once      int      `json:"once"`
	Top       []page   `json:"top"`
	Runs      []run    `json:"runs"`
	Coins     []guess  `json:"coins"`
	Names     []string `json:"names"`
	Stream    []int    `json:"stream"`
	Checks    []run    `json:"checks"` // the first views again, to compare with the page's own counting
}

func main() {
	folder := flag.String("data", "data/full", "folder of hourly files")
	out := flag.String("out", "fingers/results.json", "where to write")
	flag.Parse()
	if err := count(*folder, *out); err != nil {
		log.Fatal(err)
	}
}

func load(folder string) ([]string, []uint64, error) {
	files, err := filepath.Glob(filepath.Join(folder, "*.gz"))
	if err != nil {
		return nil, nil, err
	}
	ids := map[string]uint32{}
	var names []string
	var counts []uint64
	for _, name := range files {
		file, err := os.Open(name)
		if err != nil {
			return nil, nil, err
		}
		unzipped, err := gzip.NewReader(file)
		if err != nil {
			return nil, nil, err
		}
		lines := bufio.NewScanner(unzipped)
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			part := strings.Split(lines.Text(), " ")
			if !article(part[1]) {
				continue
			}
			// The phone site and the desktop site show the same page.
			key := part[0][:2] + " " + part[1]
			id, ok := ids[key]
			if !ok {
				id = uint32(len(names))
				ids[key] = id
				names = append(names, key)
				counts = append(counts, 0)
			}
			n, err := strconv.ParseUint(part[2], 10, 64)
			if err != nil {
				return nil, nil, err
			}
			counts[id] += n
		}
		if err := lines.Err(); err != nil {
			return nil, nil, err
		}
		if err := file.Close(); err != nil {
			return nil, nil, err
		}
	}
	return names, counts, nil
}

func show(key string) string { return strings.ReplaceAll(key[3:], "_", " ") }

func measure(limit int, stream []uint32, names []string, truth []uint64, real []fingers.Finger) run {
	counter := fingers.NewCounter(limit)
	for _, id := range stream {
		counter.Add(id)
	}
	held := map[uint32]int{}
	for i, f := range counter.Top(100) {
		held[f.ID] = i
	}
	result := run{Counters: limit, Bound: counter.Bound()}
	for i, f := range real {
		at, ok := held[f.ID]
		if i < 10 && ok && at < 10 {
			result.Ten++
		}
		if ok {
			result.Hundred++
		}
	}
	for _, f := range counter.Top(10) {
		result.Top = append(result.Top, page{show(names[f.ID]), f.Count, truth[f.ID]})
	}
	return result
}

func biggest(counts []uint64) []fingers.Finger {
	order := make([]fingers.Finger, 0, len(counts))
	for id, n := range counts {
		if n > 0 {
			order = append(order, fingers.Finger{ID: uint32(id), Count: n})
		}
	}
	slices.SortFunc(order, func(a, b fingers.Finger) int {
		if a.Count != b.Count {
			return int(b.Count) - int(a.Count)
		}
		return int(a.ID) - int(b.ID)
	})
	return order[:min(100, len(order))]
}

func count(folder, out string) error {
	names, counts, err := load(folder)
	if err != nil {
		return err
	}
	// The files only say how many. Put every single view in a row and shuffle, the same way each time.
	var stream []uint32
	result := report{Pages: len(names)}
	for id, n := range counts {
		result.NameBytes += len(names[id])
		if n == 1 {
			result.Once++
		}
		for range n {
			stream = append(stream, uint32(id))
		}
	}
	random := rand.New(rand.NewPCG(2026, 11))
	random.Shuffle(len(stream), func(i, j int) { stream[i], stream[j] = stream[j], stream[i] })
	result.Views = len(stream)
	real := biggest(counts)
	for _, f := range real[:10] {
		result.Top = append(result.Top, page{show(names[f.ID]), f.Count, f.Count})
	}
	for _, limit := range []int{10, 30, 100, 300, 1000, 3000, 10000, 30000} {
		result.Runs = append(result.Runs, measure(limit, stream, names, counts, real))
	}
	for bits := 4; bits <= 14; bits += 2 {
		coins := fingers.NewCoins(bits)
		for _, name := range names {
			coins.Add(fingers.Mix(name))
		}
		g := coins.Guess()
		result.Coins = append(result.Coins, guess{1 << bits, uint64(math.Round(g)), math.Round(1000*(g/float64(len(names))-1)) / 10})
	}
	// Hand the page the first few views to count for itself.
	short, local, small := map[uint32]uint32{}, make([]uint64, 0), make([]uint32, 0, sample)
	var shown []string
	for _, id := range stream {
		if len(small) == sample {
			break
		}
		if hidden(names[id]) {
			continue
		}
		at, ok := short[id]
		if !ok {
			at = uint32(len(shown))
			short[id] = at
			shown = append(shown, names[id])
			local = append(local, 0)
		}
		local[at]++
		small = append(small, at)
		result.Stream = append(result.Stream, int(at))
	}
	for _, name := range shown {
		result.Names = append(result.Names, show(name))
	}
	for _, limit := range []int{10, 100, 1000, 10000} {
		result.Checks = append(result.Checks, measure(limit, small, shown, local, biggest(local)))
	}
	text, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return os.WriteFile(out, append(text, '\n'), 0o644)
}
