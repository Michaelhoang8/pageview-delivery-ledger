# Counted once

Which Wikipedia pages were read the most on one night in November? There are three million to keep track of. This tries it with ten fingers.

![Two big green hands with a Wikipedia page written on each finger. New pages keep taking over the finger with the smallest count](docs/images/fingers.webp)

**Try it:** download [`fingers/index.html`](fingers/index.html) and open it. It’s one file and works offline.

The rule: one finger per page, and when they’re all busy, a new page takes over the finger with the smallest count. With ten fingers the list is nonsense. Then you grow some more.

| Fingers | Of the real top ten | Off by, at most |
| --- | --- | --- |
| 10 | 0 right | 2,451,866 |
| 1,000 | 4 right | 24,518 |
| **3,000** | **all 10, every count exact** | 8,172 |

So 3,000 counters do the work of 3,069,818. That’s about 1 for every 1,000 pages, and the count can never come out too low. This is how trending lists and traffic alarms keep up without remembering everything.

There’s a second trick for counting how many *different* pages went by. It uses 1,024 bytes, and guesses 3,078,320 when the answer is 3,069,818.

## Getting the data in, exactly once

The other half is a Go program that loads each hour of page views into a ClickHouse database. Things go wrong when you move data: the power goes, the connection drops, a reply gets lost and you don’t know if it worked. This gets every hour in once, whole, whatever happens.

![Three hours of Wikipedia page views, and the six steps one of them went through to get in](docs/images/hours.webp)

- **It was really killed.** Seven times, at every awkward moment, plus three cut connections. Each time it picked up where it left off with all its lines there, once.
- **Nobody sees half an hour of data.** One count was corrected while other programs read the same hour 57 times. Each got the old version or the new one, never a mix.
- **It’s checked against the source.** 6,557,898 lines and 25,578,375 views, added up again by a separate Python program, down to a fingerprint of every byte.
- **Looking up a page reads 24,576 lines instead of 6.5 million,** because the data is sorted by page name. That took 6 ms instead of 113.

![The checks where the program was killed or cut off, and a strip showing every reader getting a whole version](docs/images/breaks.webp)

## Run it

You need Go 1.27.4, Python 3.13 and Docker.

```sh
docker compose up -d --wait
go build -mod=vendor -o runtime/ledger ./cmd/ledger
python scripts/reconcile.py --scope ci --binary runtime/ledger
python scripts/qualify.py --binary runtime/ledger
python scripts/preview.py --scope ci --binary runtime/ledger
```

Then open http://127.0.0.1:8857. That loads the French pages only; `--scope full` loads everything. On Windows, name the program `runtime/ledger.exe` and leave out `--binary`.

To do the finger counting again from the raw files, which takes about a minute: `go run -mod=vendor ./cmd/fingers`

<details>
<summary><b>Good to know</b></summary>

- These are page views, not people.
- The files only say how many views each page got each hour, so the order they arrive in is shuffled. A different order can change the list when there are too few fingers.
- “Exactly once” holds while one copy of the program is in charge of its database. Two copies writing to the same one is not covered.
- The timings are from one computer with the data already warm in memory.
- More: [how it’s built](docs/ARCHITECTURE.md), [what was measured](docs/RESULTS.md), [what was checked](docs/VALIDATION.md), [how to run it](docs/RUNBOOK.md), [what it guards against](docs/THREAT-MODEL.md), [where the data comes from](docs/PROVENANCE.md).

</details>

## Checking it

```sh
go test -mod=vendor -race ./...
node --test fingers/count.test.js
python scripts/verify_retained.py
python -m unittest discover -s scripts
```

The finger counting is written in Go and again in JavaScript, and both have to give the same answer.

Code: [MIT](LICENSE). Page views: [Wikimedia Foundation](https://dumps.wikimedia.org/other/pageviews/readme.html), [CC0](data/LICENSE.md). Fonts are under the SIL Open Font License.
