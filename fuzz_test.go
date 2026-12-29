package fourd

import (
	"database/sql/driver"
	"strings"
	"testing"
)

// Whatever the statement, the placeholders found are where they claim to be,
// and what is sent instead of them is a "?" or NULL.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"SELECT ? FROM T WHERE a = ?", "SELECT :a, @b, :a", "'?' \"?\" [?] -- ?\n ? /* ? */ ?", "'it''s ?' ?", "'\\' ?",
		"a;", "a; b", "a; -- ?", "'", "[", "/*", "--", ":", "@", "::a", ":a:b", "?:a", "é ?", "\x00", "{d '2024-01-01'} ?",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		s, err := parse(text)
		if err != nil {
			return
		}
		end := 0
		for _, p := range s.placeholders {
			if p.start < end || p.end <= p.start || p.end > len(text) {
				t.Fatalf("%+v in %q", p, text)
			}
			end = p.end
			if got := text[p.start:p.end]; p.name == "" && got != "?" || p.name != "" && got[1:] != p.name {
				t.Fatalf("%+v in %q", p, text)
			}
		}
		values := make([]driver.NamedValue, s.inputs())
		for i := range values {
			values[i] = driver.NamedValue{Ordinal: i + 1, Value: int64(i)}
			if s.named {
				values[i].Name = s.names[i]
			}
		}
		sent, count, _, err := s.bind(values)
		if err != nil || count != len(s.placeholders) {
			t.Fatal(count, err)
		}
		// What is sent has as many placeholders, all of them "?".
		if count > 0 {
			again, err := parse(sent)
			if err != nil || again.named || len(again.placeholders) != count {
				t.Fatalf("%q became %q", text, sent)
			}
		}
		for i := range values {
			values[i].Value = nil
		}
		sent, count, _, err = s.bind(values)
		if err != nil || count != 0 || len(s.placeholders) > 0 && !strings.Contains(sent, "NULL") {
			t.Fatal(sent, count, err)
		}
	})
}

func FuzzParseDSN(f *testing.F) {
	for _, s := range []string{"fourd://", "fourd://u:p@h:1/?page_size=5&connect_timeout=1.5", "fourd://[::1]:19812", "fourd://h/?image_types=png+jpg"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, dsn string) {
		c, err := ParseDSN(dsn)
		if err != nil {
			return
		}
		if c.Host == "" {
			c.Host = defaultHost
		}
		if again, err := ParseDSN(FormatDSN(c)); err != nil || again != c {
			t.Fatalf("%q became %q: %v", dsn, FormatDSN(c), err)
		}
	})
}
