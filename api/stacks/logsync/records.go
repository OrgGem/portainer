package logsync

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

const maxRecord = 4 << 20

func (j Job) delimitedToLog() bool {
	return (j.Codec == "CSV" || j.Codec == "TSV") && strings.EqualFold(path.Ext(j.Pattern), ".log")
}

func (j Job) decodeRecord(line string) (string, error) {
	if !utf8.ValidString(line) {
		return "", errors.New("invalid UTF-8 in archive")
	}
	switch j.Codec {
	case "JSONL":
		if !json.Valid([]byte(line)) {
			return "", errors.New("invalid JSONL record")
		}
	case "CSV", "TSV":
		r := csv.NewReader(strings.NewReader(line))
		if j.Codec == "TSV" {
			r.Comma = '\t'
		} else {
			r.Comma = rune(j.Separator[0])
		}
		fields, err := r.Read()
		if err != nil {
			return "", errors.New("invalid delimited record")
		}
		if _, err := r.Read(); err != io.EOF {
			return "", errors.New("expected one delimited record")
		}
		if len(fields) == 1 && j.delimitedToLog() && strings.HasPrefix(line, `"`) && strings.HasSuffix(line, `"`) {
			// Decode exactly one CSV wrapper. Use the validated wire bytes
			// because csv.Reader normalizes embedded CRLF to LF.
			return strings.ReplaceAll(line[1:len(line)-1], `""`, `"`), nil
		}
	}
	return line, nil
}

func (j Job) Transform(line string) (string, error) {
	// Preview also accepts an arbitrary sample, including an empty line.
	if j.delimitedToLog() {
		if decoded, err := j.decodeRecord(line); err == nil {
			line = decoded
		}
	}
	return j.trimRecord(line)
}

func (j Job) trimRecord(line string) (string, error) {
	out := j.Line(line)
	if out == line {
		return out, nil
	}
	pattern := strings.ToUpper(j.Pattern)
	if strings.HasSuffix(pattern, ".{EXT}") || strings.HasSuffix(pattern, "."+j.Codec) {
		if _, err := j.decodeRecord(out); err != nil {
			return "", errors.New("trim would break the structured output. Use .log or .txt for plain text")
		}
	}
	return out, nil
}

// Vector emits one terminated record at a time. Count balanced CSV quotes
// across embedded newlines, then validate the complete record with encoding/csv.
// Keep the original bytes of quoted fields, including embedded CRLF.
func (j Job) copyRecords(dst io.Writer, src io.Reader) (int64, error) {
	r := bufio.NewReaderSize(src, 64<<10)
	var record []byte
	var rows int64
	var quotes int
	for {
		chunk, err := r.ReadSlice('\n')
		if err == io.EOF && len(chunk) == 0 && len(record) == 0 {
			return rows, nil
		}
		if err != nil && err != bufio.ErrBufferFull {
			return rows, errors.New("incomplete or unreadable archive record")
		}
		if len(record)+len(chunk) > maxRecord {
			return rows, errors.New("archive record exceeds 4 MiB")
		}
		record = append(record, chunk...)
		if j.Codec == "CSV" || j.Codec == "TSV" {
			quotes += bytes.Count(chunk, []byte{'"'})
		}
		if err == bufio.ErrBufferFull || quotes%2 != 0 {
			continue
		}
		line := strings.TrimSuffix(string(record[:len(record)-1]), "\r")
		line, err = j.decodeRecord(line)
		if err != nil {
			return rows, err
		}
		out, err := j.trimRecord(line)
		if err != nil {
			return rows, err
		}
		if _, err = io.WriteString(dst, out+"\n"); err != nil {
			return rows, err
		}
		rows++
		record = record[:0]
		quotes = 0
	}
}
