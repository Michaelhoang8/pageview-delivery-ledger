# Source and transformation provenance

Retrieved and verified 2026-11-29 from the official Wikimedia hourly pageview
dump service. The three original archives contain 13,768,821 publisher rows;
all gzip streams were fully decompressed and CRC checked. `data/source-lock.json`
pins their URLs, sizes, Last-Modified values, project counts and SHA-256 digests.

The full extract retains every `en`, `en.m`, `fr`, `fr.m` row: 6,557,898 rows.
The CI extract retains every `fr`, `fr.m` row: 560,376 rows. Both retain original
line bytes, order, title tokens and count representations. Only selection and
deterministic gzip recompression occur. Largest committed gzip is 18,240,668
bytes. Original archives stay in ignored `.cache/source/`.

```sh
python scripts/extract.py
python scripts/verify_retained.py
```

`extract.py` checks pinned publisher hashes before processing and emits gzip
with timestamp zero. A transparent identifying User-Agent is used when a missing
original archive must be downloaded. Anonymous requests returned 403 during
source discovery. Normal tests use committed extracts and require no publisher
network access.

## Publisher format references

- [Pageview format](https://wikitech.wikimedia.org/wiki/Data_Platform/Data_Lake/Traffic/Pageviews),
  read 2026-11-29, observed revision 2480297: the filename marks interval end;
  rows contain project, title, count and a legacy response-size field. Mobile
  site domains remain distinguishable. Titles must not be normalized when byte
  provenance matters.
- [Dataset README](https://dumps.wikimedia.org/other/pageviews/readme.html) and
  [legal notice](https://dumps.wikimedia.org/legal.html): Analytics datasets are
  CC0. This does not relicense website documentation or logos.

The selected modern legacy-field values are all zero. This project does not
interpret them as bytes served. Quoted/backslash-escaped title tokens cause raw
byte-order inversions; the extractor records those instead of incorrectly
requiring lexical order on the exported token bytes. Source ordinals preserve
the publisher's actual order.

## Runtime and artifacts

- Go 1.27.4; bbolt 1.5.0 and x/sys 0.45.0 locked in go.mod/go.sum and vendored
  with upstream license notices.
- Official ClickHouse 26.8.50.9 image pinned in compose.yaml to
  `sha256:14537a5967d3db76ad06f7ba1ac07fff71c7f3578e837c91e92aacf4327caa00`.
  [Official release](https://github.com/ClickHouse/ClickHouse/releases/tag/v26.8.50.9-lts).
- Chromium 145.0.7632.6 through Playwright 1.58.0; the browser check
  writes its report to runtime/browser-validation.json. MP4 transcodes the browser's recorded WebM;
  no generated or composited UI frames are used.
- Controlled failures use the first 2,000 rows from committed extracts. One
  deliberate first-row count increment tests equal-row-count corrections. It
  is not described as a real publisher change. Hostile HTML-looking title text
  is a browser-only response fixture, never added to source datasets.

## Counting on your fingers

`fingers/results.json` is written by `go run ./cmd/fingers` from the same three
hours. Phone and desktop views of a page are added together. Front pages, search
and other pages that aren't articles are left out, which leaves 24,518,660 views
of 3,069,818 pages. The files only give hourly totals, so the views are put in a
row and shuffled with a fixed seed. The animated hands use the first 20,000 of
them, minus some adult and upsetting titles; every other figure uses them all.

- Finger counting: Metwally, Agrawal and El Abbadi, "Efficient Computation of
  Frequent and Top-k Elements in Data Streams", 2005 (Space-Saving).
- Coin flips: Flajolet, Fusy, Gandouet and Meunier, "HyperLogLog", 2007.
- Fonts: Rammetto One and Manrope, SIL Open Font License, texts in `fingers/page`.
