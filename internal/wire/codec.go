package wire

import (
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

var errTruncated = errors.New("the server's reply is damaged")

// ErrFloat is returned for columns of type VK_FLOAT.
var ErrFloat = errors.New("columns of 4D's Float type are not supported; CAST them AS REAL or AS VARCHAR")

// Millis is a value of type Duration as Decoder returns it.
type Millis int64

// Decoder reads the rows of a Page. A cell is '0' for NULL, or '1' and the
// value as it is on the wire.
type Decoder struct {
	data []byte
}

// Reset starts with another page.
func (d *Decoder) Reset(data []byte) { d.data = data }

// Len returns the number of bytes that are left.
func (d *Decoder) Len() int { return len(d.data) }

func (d *Decoder) take(n int) ([]byte, error) {
	if n < 0 || n > len(d.data) {
		return nil, errTruncated
	}
	b := d.data[:n:n]
	d.data = d.data[n:]
	return b, nil
}

// Row reads one row into dst, which has as many elements as columns. Byte
// slices point into the page. If it fails, the rest of the page is unreadable,
// except after ErrFloat.
func (d *Decoder) Row(columns []Column, dst []driver.Value) error {
	var unsupported error
	for i := range columns {
		status, err := d.take(1)
		if err != nil {
			return err
		}
		switch status[0] {
		case '0':
			dst[i] = nil
		case '1':
			dst[i], err = d.value(columns[i].Type)
			if err == ErrFloat {
				unsupported = fmt.Errorf("column %q: %w", columns[i].Name, err)
			} else if err != nil {
				return err
			}
		default:
			return errTruncated
		}
	}
	return unsupported
}

func (d *Decoder) value(t Type) (driver.Value, error) {
	le := binary.LittleEndian
	switch t {
	case Boolean, Byte, Word:
		b, err := d.take(2)
		if err != nil {
			return nil, err
		}
		if t == Boolean {
			return le.Uint16(b) != 0, nil
		}
		return int64(int16(le.Uint16(b))), nil
	case Long:
		b, err := d.take(4)
		if err != nil {
			return nil, err
		}
		return int64(int32(le.Uint32(b))), nil
	case Long8, Real, Duration, Date, Timestamp:
		b, err := d.take(8)
		if err != nil {
			return nil, err
		}
		switch t {
		case Long8:
			return int64(le.Uint64(b)), nil
		case Real:
			return math.Float64frombits(le.Uint64(b)), nil
		case Duration:
			return Millis(le.Uint64(b)), nil
		}
		return date(int(int16(le.Uint16(b))), int(b[2]), int(b[3]), le.Uint32(b[4:]))
	case Float:
		b, err := d.take(9)
		if err != nil {
			return nil, err
		}
		if _, err = d.take(int(int32(le.Uint32(b[5:])))); err != nil {
			return nil, err
		}
		return nil, ErrFloat
	case Text, String:
		n, err := d.length()
		if err != nil {
			return nil, err
		}
		if n > 0 {
			return nil, errTruncated // the library turns UTF-8 into UTF-16
		}
		b, err := d.take(-n * 2)
		if err != nil {
			return nil, err
		}
		return decodeText(b), nil
	case Blob, Image, Object:
		n, err := d.length()
		if err != nil {
			return nil, err
		}
		b, err := d.take(n)
		if err != nil {
			return nil, err
		}
		return b, nil
	}
	return nil, fmt.Errorf("unknown column type %d", t)
}

func (d *Decoder) length() (int, error) {
	b, err := d.take(4)
	if err != nil {
		return 0, err
	}
	return int(int32(binary.LittleEndian.Uint32(b))), nil
}

// date returns nil for 4D's empty date, 0000-00-00.
func date(year, month, day int, ms uint32) (driver.Value, error) {
	if year == 0 && month == 0 && day == 0 {
		return nil, nil
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return nil, fmt.Errorf("the server sent the invalid date %04d-%02d-%02d", year, month, day)
	}
	return t.Add(time.Duration(ms) * time.Millisecond), nil
}

// decodeText turns UTF-16LE into a string. Lone surrogates become U+FFFD.
func decodeText(b []byte) string {
	units := len(b) / 2
	if units == 0 {
		return ""
	}
	// Most text is ASCII or close to it.
	out := make([]byte, 0, units+units/8)
	for i := 0; i < units; i++ {
		u := rune(b[2*i]) | rune(b[2*i+1])<<8
		if u < utf8.RuneSelf {
			out = append(out, byte(u))
			continue
		}
		if utf16.IsSurrogate(u) {
			var next rune
			if i+1 < units {
				next = rune(b[2*i+2]) | rune(b[2*i+3])<<8
			}
			if u = utf16.DecodeRune(u, next); u != utf8.RuneError {
				i++
			}
		}
		out = utf8.AppendRune(out, u)
	}
	return unsafe.String(unsafe.SliceData(out), len(out)) // out is not used again
}

// The Append functions encode parameters: a type byte and the value, numbers in
// this machine's byte order, text and bytes after their int32 length.

func AppendBool(b []byte, v bool) []byte {
	var n uint16
	if v {
		n = 1
	}
	return binary.NativeEndian.AppendUint16(append(b, byte(Boolean)), n)
}

func AppendInt(b []byte, v int64) []byte {
	if v >= math.MinInt32 && v <= math.MaxInt32 {
		return binary.NativeEndian.AppendUint32(append(b, byte(Long)), uint32(int32(v)))
	}
	return binary.NativeEndian.AppendUint64(append(b, byte(Long8)), uint64(v))
}

func AppendReal(b []byte, v float64) []byte {
	return binary.NativeEndian.AppendUint64(append(b, byte(Real)), math.Float64bits(v))
}

func AppendMillis(b []byte, ms int64) []byte {
	return binary.NativeEndian.AppendUint64(append(b, byte(Duration)), uint64(ms))
}

// AppendTime encodes the date and the time of day that t shows in its own
// location, to the millisecond.
func AppendTime(b []byte, t time.Time) ([]byte, error) {
	year, month, day := t.Date()
	if year < 0 || year > math.MaxInt16 {
		return b, fmt.Errorf("4D cannot store the year %d", year)
	}
	hour, minute, second := t.Clock()
	ms := ((hour*60+minute)*60+second)*1000 + t.Nanosecond()/1e6
	b = binary.NativeEndian.AppendUint16(append(b, byte(Timestamp)), uint16(year))
	b = append(b, byte(month), byte(day))
	return binary.NativeEndian.AppendUint32(b, uint32(ms)), nil
}

var errTooLong = errors.New("the value is too long for 4D")

// AppendText fails if v is not valid UTF-8.
func AppendText(b []byte, v string) ([]byte, error) {
	if len(v) > math.MaxInt32/2 {
		return b, errTooLong
	}
	b = append(b, byte(String), 0, 0, 0, 0)
	start := len(b)
	for i := 0; i < len(v); {
		if c := v[i]; c < utf8.RuneSelf {
			b = append(b, c, 0)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(v[i:])
		if r == utf8.RuneError && size == 1 {
			return b, errors.New("the text is not valid UTF-8; pass binary data as []byte")
		}
		i += size
		if r < 0x10000 {
			b = binary.LittleEndian.AppendUint16(b, uint16(r))
		} else {
			high, low := utf16.EncodeRune(r)
			b = binary.LittleEndian.AppendUint16(b, uint16(high))
			b = binary.LittleEndian.AppendUint16(b, uint16(low))
		}
	}
	binary.NativeEndian.PutUint32(b[start-4:], uint32((len(b)-start)/2))
	return b, nil
}

func AppendBytes(b, v []byte) ([]byte, error) {
	if len(v) > math.MaxInt32 {
		return b, errTooLong
	}
	b = binary.NativeEndian.AppendUint32(append(b, byte(Blob)), uint32(len(v)))
	return append(b, v...), nil
}
