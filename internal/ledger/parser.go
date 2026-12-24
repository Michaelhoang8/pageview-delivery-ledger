package ledger

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"math/big"
	"strconv"
	"time"
)

type Row struct {
	Ordinal             uint32
	Project, Title, Raw []byte
	Views, Legacy       uint64
}

// Scan never decodes, unquotes, URL-normalizes or sorts publisher title tokens.
// Raw includes the original LF so an ordered ClickHouse export can reproduce its
// exact SHA-256. The callback must consume byte slices before the next iteration.
func Scan(compressed []byte, consume func(Row) error) (Stats, error) {
	stats := Stats{Projects: map[string]uint32{}}
	if len(compressed) == 0 || len(compressed) > MaxCompressedBytes {
		return stats, fail("compressed_size_limit", 413)
	}
	archive, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return stats, fail("invalid_gzip", 422)
	}
	defer archive.Close()
	reader := bufio.NewReaderSize(io.LimitReader(archive, MaxRawBytes+1), MaxLineBytes+1)
	hasher := sha256.New()
	sum := new(big.Int)
	scratch := new(big.Int)
	for {
		line, err := reader.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 {
			break
		}
		if err != nil {
			return stats, fail("invalid_or_truncated_row", 422)
		}
		stats.RawBytes += int64(len(line))
		if stats.RawBytes > MaxRawBytes {
			return stats, fail("decompressed_size_limit", 413)
		}
		if len(line) > MaxLineBytes {
			return stats, fail("line_size_limit", 422)
		}
		fields := bytes.Split(line[:len(line)-1], []byte{' '})
		if len(fields) != 4 || len(fields[1]) == 0 {
			return stats, fail("invalid_field_count", 422)
		}
		project := string(fields[0])
		if project != "en" && project != "en.m" && project != "fr" && project != "fr.m" {
			return stats, fail("project_outside_contract", 422)
		}
		number := func(value []byte) (uint64, error) {
			if len(value) == 0 {
				return 0, fail("invalid_unsigned_count", 422)
			}
			for _, char := range value {
				if char < '0' || char > '9' {
					return 0, fail("invalid_unsigned_count", 422)
				}
			}
			parsed, err := strconv.ParseUint(string(value), 10, 64)
			if err != nil {
				return 0, fail("unsigned_count_overflow", 422)
			}
			return parsed, nil
		}
		views, err := number(fields[2])
		if err != nil {
			return stats, err
		}
		legacy, err := number(fields[3])
		if err != nil {
			return stats, err
		}
		stats.Rows++
		if stats.Rows > MaxRows {
			return stats, fail("row_count_limit", 413)
		}
		stats.Projects[project]++
		hasher.Write(line)
		sum.Add(sum, scratch.SetUint64(views))
		if consume != nil {
			if err := consume(Row{Ordinal: stats.Rows, Project: fields[0], Title: fields[1], Raw: line, Views: views, Legacy: legacy}); err != nil {
				return stats, err
			}
		}
	}
	if stats.Rows == 0 {
		return stats, fail("empty_partition_not_supported", 422)
	}
	stats.Views = sum.String()
	stats.RawSHA256 = hex.EncodeToString(hasher.Sum(nil))
	return stats, nil
}

func rowBinary(w io.Writer, payload []byte, d Delivery) error {
	output := bufio.NewWriterSize(w, 128*1024)
	end, err := time.Parse(time.RFC3339, d.IntervalEnd)
	if err != nil {
		return err
	}
	text := func(value []byte) error {
		header := make([]byte, binary.MaxVarintLen64)
		n := binary.PutUvarint(header, uint64(len(value)))
		if _, err := output.Write(header[:n]); err != nil {
			return err
		}
		_, err := output.Write(value)
		return err
	}
	fixed := make([]byte, 16)
	_, err = Scan(payload, func(row Row) error {
		binary.LittleEndian.PutUint32(fixed[:4], uint32(end.Unix()))
		binary.LittleEndian.PutUint32(fixed[4:8], row.Ordinal)
		if _, err := output.Write(fixed[:8]); err != nil {
			return err
		}
		if err := text(row.Project); err != nil {
			return err
		}
		if err := text(row.Title); err != nil {
			return err
		}
		binary.LittleEndian.PutUint64(fixed[:8], row.Views)
		binary.LittleEndian.PutUint64(fixed[8:], row.Legacy)
		if _, err := output.Write(fixed); err != nil {
			return err
		}
		if err := text(row.Raw); err != nil {
			return err
		}
		if err := text([]byte(d.Key)); err != nil {
			return err
		}
		if _, err := output.WriteString(d.Stats.RawSHA256); err != nil {
			return err
		}
		binary.LittleEndian.PutUint32(fixed[:4], d.Revision)
		_, err := output.Write(fixed[:4])
		return err
	})
	if err != nil {
		return err
	}
	return output.Flush()
}
