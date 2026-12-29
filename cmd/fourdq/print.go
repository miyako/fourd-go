package main

import (
	"bufio"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A printer writes a result. The values are only valid during the call of row.
type printer interface {
	begin(columns []string) error
	row(values []any) error
	end() error
}

var printers = map[string]func(io.Writer) printer{
	"table": func(w io.Writer) printer { return &tablePrinter{w: bufio.NewWriter(w)} },
	"csv":   func(w io.Writer) printer { return &csvPrinter{w: csv.NewWriter(w)} },
	"jsonl": func(w io.Writer) printer { return &jsonPrinter{w: bufio.NewWriter(w)} },
}

// text returns a value other than NULL and binary data as text.
func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case time.Time:
		if v.Equal(v.Truncate(24 * time.Hour)) {
			return v.Format(time.DateOnly)
		}
		return v.Format("2006-01-02T15:04:05.000")
	}
	return fmt.Sprint(v)
}

type csvPrinter struct{ w *csv.Writer }

func (p *csvPrinter) begin(columns []string) error { return p.w.Write(columns) }

func (p *csvPrinter) row(values []any) error {
	fields := make([]string, len(values))
	for i, v := range values {
		switch v := v.(type) {
		case nil:
		case []byte:
			fields[i] = base64.StdEncoding.EncodeToString(v)
		default:
			fields[i] = text(v)
		}
	}
	return p.w.Write(fields)
}

func (p *csvPrinter) end() error {
	p.w.Flush()
	return p.w.Error()
}

type jsonPrinter struct {
	w    *bufio.Writer
	keys [][]byte
}

func (p *jsonPrinter) begin(columns []string) error {
	for _, name := range columns {
		key, err := json.Marshal(name)
		if err != nil {
			return err
		}
		p.keys = append(p.keys, key)
	}
	return nil
}

func (p *jsonPrinter) row(values []any) error {
	p.w.WriteByte('{')
	for i, v := range values {
		if i > 0 {
			p.w.WriteByte(',')
		}
		p.w.Write(p.keys[i])
		p.w.WriteByte(':')
		switch f, isFloat := v.(float64); {
		case isFloat && (math.IsInf(f, 0) || math.IsNaN(f)):
			v = text(v) // JSON has no such numbers
		case v == nil, isFloat:
		default:
			switch v.(type) {
			case bool, int64, []byte: // binary data becomes base64
			default:
				v = text(v)
			}
		}
		value, err := json.Marshal(v)
		if err != nil {
			return err
		}
		p.w.Write(value)
	}
	_, err := p.w.WriteString("}\n")
	return err
}

func (p *jsonPrinter) end() error { return p.w.Flush() }

// tablePrinter keeps all rows until the end, to know the width of the columns.
type tablePrinter struct {
	w       *bufio.Writer
	rows    [][]string
	numeric []bool
	widths  []int
}

func (p *tablePrinter) begin(columns []string) error {
	p.numeric = make([]bool, len(columns))
	p.widths = make([]int, len(columns))
	p.add(columns)
	return nil
}

func (p *tablePrinter) add(cells []string) {
	row := make([]string, len(cells))
	for i, s := range cells {
		row[i] = printable(s)
		p.widths[i] = max(p.widths[i], utf8.RuneCountInString(row[i]))
	}
	p.rows = append(p.rows, row)
}

// printable keeps the data from moving the cursor or worse.
func printable(s string) string {
	if !strings.ContainsFunc(s, unicode.IsControl) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			quoted := strconv.QuoteRune(r)
			b.WriteString(quoted[1 : len(quoted)-1])
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (p *tablePrinter) row(values []any) error {
	cells := make([]string, len(values))
	for i, v := range values {
		switch v := v.(type) {
		case nil:
			cells[i] = "NULL"
		case []byte:
			cells[i] = fmt.Sprintf("(%d bytes)", len(v))
		case int64, float64:
			p.numeric[i] = true
			cells[i] = text(v)
		default:
			cells[i] = text(v)
		}
	}
	p.add(cells)
	return nil
}

func (p *tablePrinter) end() error {
	for n, row := range p.rows {
		for i, cell := range row {
			if i > 0 {
				p.w.WriteString("  ")
			}
			padding := strings.Repeat(" ", p.widths[i]-utf8.RuneCountInString(cell))
			switch {
			case p.numeric[i]:
				p.w.WriteString(padding + cell)
			case i == len(row)-1:
				p.w.WriteString(cell)
			default:
				p.w.WriteString(cell + padding)
			}
		}
		p.w.WriteByte('\n')
		if n == 0 {
			for i, width := range p.widths {
				if i > 0 {
					p.w.WriteString("  ")
				}
				p.w.WriteString(strings.Repeat("-", width))
			}
			p.w.WriteByte('\n')
		}
	}
	return p.w.Flush()
}
