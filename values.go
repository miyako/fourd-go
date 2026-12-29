package fourd

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/miyako/go-fourd/internal/wire"
)

// Duration is a value of 4D's type Time, which is a length of time and may
// exceed 24 hours. Rows contain it, and it can be scanned into a
// [time.Duration] just as well. 4D stores milliseconds; the rest is cut off.
type Duration time.Duration

// String formats the duration as 4D does: 08:30:00, with milliseconds if there
// are any.
func (d Duration) String() string {
	ms := time.Duration(d).Milliseconds()
	sign := ""
	if ms < 0 {
		sign, ms = "-", -ms
	}
	s := fmt.Sprintf("%s%02d:%02d:%02d", sign, ms/3600000, ms/60000%60, ms/1000%60)
	if ms%1000 != 0 {
		s += fmt.Sprintf(".%03d", ms%1000)
	}
	return s
}

// Scan implements [sql.Scanner]. It takes durations and text such as
// "08:30:00.250".
func (d *Duration) Scan(value any) error {
	switch v := value.(type) {
	case Duration:
		*d = v
		return nil
	case time.Duration:
		*d = Duration(v)
		return nil
	case string:
		parsed, err := parseDuration(v)
		if err == nil {
			*d = parsed
		}
		return err
	case []byte:
		return d.Scan(string(v))
	case nil:
		return errors.New("fourd: cannot scan NULL into a Duration; use NullDuration")
	}
	return fmt.Errorf("fourd: cannot scan %T into a Duration", value)
}

// Value implements [driver.Valuer] for the sake of other drivers. This one
// takes a Duration as it is.
func (d Duration) Value() (driver.Value, error) { return d.String(), nil }

func parseDuration(s string) (Duration, error) {
	invalid := fmt.Errorf("fourd: %q is not a time such as 08:30:00", s)
	text, negative := strings.CutPrefix(s, "-")
	parts := strings.Split(text, ":")
	if len(parts) != 3 {
		return 0, invalid
	}
	seconds, fraction, _ := strings.Cut(parts[2], ".")
	total := int64(0)
	for i, part := range []string{parts[0], parts[1], seconds} {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || i > 0 && n > 59 {
			return 0, invalid
		}
		total = total*60 + int64(n)
	}
	if total > math.MaxInt64/int64(time.Second)-1 {
		return 0, invalid
	}
	total *= int64(time.Second)
	if fraction != "" {
		n, err := strconv.ParseUint((fraction + "00000000")[:9], 10, 32)
		if err != nil || len(fraction) > 9 {
			return 0, invalid
		}
		total += int64(n)
	}
	if negative {
		total = -total
	}
	return Duration(total), nil
}

// NullDuration is a [time.Duration] that may be NULL, for 4D's type Time.
type NullDuration struct {
	Duration time.Duration
	Valid    bool // Duration is not NULL
}

// Scan implements [sql.Scanner].
func (n *NullDuration) Scan(value any) error {
	if value == nil {
		*n = NullDuration{}
		return nil
	}
	n.Valid = true
	return (*Duration)(&n.Duration).Scan(value)
}

// Value implements [driver.Valuer]; see [Duration.Value].
func (n NullDuration) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return Duration(n.Duration).Value()
}

var errObject = errors.New("4D cannot take objects as parameters; pass JSON text and store it in a text field, or write the object with 4D code")

// checkValue turns an argument into one of the types that appendValue takes:
// nil, bool, int64, float64, string, []byte, time.Time and time.Duration.
func checkValue(value any) (driver.Value, error) {
	for range 8 { // a Valuer may return another one, but not for ever
		switch v := value.(type) {
		case nil, bool, int64, float64, string, time.Time, time.Duration:
			return v, nil
		case []byte:
			if v == nil {
				return nil, nil
			}
			return v, nil
		case Duration:
			return time.Duration(v), nil
		case NullDuration:
			if !v.Valid {
				return nil, nil
			}
			return v.Duration, nil
		case sql.Null[time.Duration]: // its Value method makes an integer of it
			if !v.Valid {
				return nil, nil
			}
			return v.V, nil
		case sql.Null[Duration]:
			if !v.Valid {
				return nil, nil
			}
			return time.Duration(v.V), nil
		}
		rv := reflect.ValueOf(value)
		if rv.Kind() == reflect.Pointer {
			if rv.IsNil() {
				return nil, nil // also if it is a Valuer, as in database/sql
			}
			if _, ok := value.(driver.Valuer); !ok {
				value = rv.Elem().Interface()
				continue
			}
		}
		if valuer, ok := value.(driver.Valuer); ok {
			next, err := valuer.Value()
			if err != nil {
				return nil, err
			}
			value = next
			continue
		}
		switch rv.Kind() {
		case reflect.Bool:
			return rv.Bool(), nil
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			return rv.Int(), nil
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			if rv.Uint() > math.MaxInt64 {
				return nil, fmt.Errorf("%d is more than 4D's largest integer", rv.Uint())
			}
			return int64(rv.Uint()), nil
		case reflect.Float32, reflect.Float64:
			return rv.Float(), nil
		case reflect.String:
			return rv.String(), nil
		case reflect.Slice:
			if rv.Type().Elem().Kind() == reflect.Uint8 {
				if rv.IsNil() {
					return nil, nil
				}
				return rv.Bytes(), nil
			}
		case reflect.Map, reflect.Struct:
			return nil, fmt.Errorf("unsupported type %T: %w", value, errObject)
		}
		return nil, fmt.Errorf("unsupported type %T", value)
	}
	return nil, fmt.Errorf("the Value method of %T does not come to an end", value)
}

func appendValue(b []byte, value driver.Value) ([]byte, error) {
	switch v := value.(type) {
	case bool:
		return wire.AppendBool(b, v), nil
	case int64:
		return wire.AppendInt(b, v), nil
	case float64:
		return wire.AppendReal(b, v), nil
	case string:
		return wire.AppendText(b, v)
	case []byte:
		return wire.AppendBytes(b, v)
	case time.Time:
		return wire.AppendTime(b, v)
	case time.Duration:
		return wire.AppendMillis(b, v.Milliseconds()), nil
	}
	return b, fmt.Errorf("unsupported type %T", value)
}
