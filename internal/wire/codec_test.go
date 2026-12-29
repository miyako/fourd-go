package wire

import (
	"database/sql/driver"
	"encoding/binary"
	"math"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Damaged pages are errors, not panics, and no value reaches beyond its page.
func FuzzDecoder(f *testing.F) {
	f.Add([]byte{4, 12}, []byte("1\x07\x00\x00\x001\xfe\xff\xff\xffa\x00b\x00"))
	f.Add([]byte{13, 8}, []byte("1\x02\x00\x00\x00ab1\xe8\x07\x02\x1d\x00\x00\x00\x00"))
	f.Add([]byte{7}, []byte("1\x01\x00\x00\x00+\x02\x00\x00\x00ab"))
	f.Add([]byte{1, 2, 3, 5, 6, 9, 10, 11, 14, 15}, []byte("0000000000"))
	f.Add([]byte{12}, []byte("1\x00\x00\x00\x80"))
	f.Add([]byte{13}, []byte("1\xff\xff\xff\x7f"))
	f.Fuzz(func(t *testing.T, types, data []byte) {
		if len(types) == 0 || len(types) > 32 {
			return
		}
		columns := make([]Column, len(types))
		for i := range types {
			columns[i].Type = Type(types[i])
		}
		row := make([]driver.Value, len(columns))
		var d Decoder
		d.Reset(data)
		for d.Len() > 0 {
			before := d.Len()
			if d.Row(columns, row) != nil {
				return
			}
			if d.Len() >= before {
				t.Fatal("no progress")
			}
			for _, v := range row {
				switch v := v.(type) {
				case string:
					if !utf8.ValidString(v) {
						t.Fatalf("%q", v)
					}
				case []byte:
					if len(v) > before || cap(v) != len(v) {
						t.Fatal(len(v), cap(v))
					}
				}
			}
		}
	})
}

func FuzzText(f *testing.F) {
	f.Add("")
	f.Add("abc é € 𝄞")
	f.Add("\xff")
	f.Fuzz(func(t *testing.T, s string) {
		b, err := AppendText(nil, s)
		if (err == nil) != utf8.ValidString(s) {
			t.Fatal(s, err)
		}
		if err != nil {
			return
		}
		if n := binary.NativeEndian.Uint32(b[1:]); int(n) != len(utf16.Encode([]rune(s))) || int(n)*2 != len(b)-5 {
			t.Fatal(n, len(b))
		}
		if got := decodeText(b[5:]); got != s {
			t.Fatalf("%q became %q", s, got)
		}
	})
}

func TestLoneSurrogates(t *testing.T) {
	for in, want := range map[string]string{
		"\x00\xd8": "\uFFFD", "\x00\xdc": "\uFFFD", "\x00\xd8a\x00": "\uFFFDa", "\x00\xd8\x00\xd8\x00\xdc": "\uFFFD\U00010000",
	} {
		if got := decodeText([]byte(in)); got != want {
			t.Errorf("%q became %q", in, got)
		}
	}
}

func TestAppendTime(t *testing.T) {
	zone := time.FixedZone("", 9*3600)
	b, err := AppendTime(nil, time.Date(2024, 2, 29, 23, 59, 59, 999999999, zone))
	if err != nil || b[0] != byte(Timestamp) {
		t.Fatal(b, err)
	}
	got, err := date(int(binary.NativeEndian.Uint16(b[1:])), int(b[3]), int(b[4]), binary.NativeEndian.Uint32(b[5:]))
	if want := time.Date(2024, 2, 29, 23, 59, 59, 999e6, time.UTC); err != nil || got != want {
		t.Error(got, err)
	}
	for _, year := range []int{-1, math.MaxInt16 + 1} {
		if _, err := AppendTime(nil, time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)); err == nil {
			t.Error("4D has no year ", year)
		}
	}
	if v, err := date(2023, 2, 29, 0); err == nil {
		t.Error(v)
	}
	if v, err := date(0, 0, 0, 0); v != nil || err != nil {
		t.Error(v, err)
	}
}
