package fourd

import (
	"database/sql/driver"
	"fmt"
	"slices"
	"strings"
)

// statement is a parsed SQL statement.
type statement struct {
	sql          string
	placeholders []placeholder
	named        bool
	names        []string // each once, in the order of appearance
}

type placeholder struct {
	start, end int
	name       string // without the colon or at sign; empty for "?"
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// skipPast returns the offset after the next `end` in sql[i:], or the length of
// sql if there is none.
func skipPast(sql string, i int, end string) int {
	if n := strings.Index(sql[min(i, len(sql)):], end); n >= 0 {
		return i + n + len(end)
	}
	return len(sql)
}

// parse finds the placeholders: "?", ":name" and "@name". They mean nothing in
// strings, [names] and comments. A backslash is an ordinary character in 4D.
func parse(sql string) (*statement, error) {
	s := &statement{sql: sql}
	if strings.IndexByte(sql, 0) >= 0 {
		return nil, &Error{SQLState: "42000", Message: "the statement contains a NUL byte"}
	}
	terminated := false
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
			continue
		case strings.HasPrefix(sql[i:], "--"):
			i = skipPast(sql, i+2, "\n")
			continue
		case strings.HasPrefix(sql[i:], "/*"):
			i = skipPast(sql, i+2, "*/")
			continue
		case c == ';':
			terminated = true
			i++
			continue
		}
		if terminated {
			// 4D would run all of them, but returns the result of the last one
			// only, and was seen to crash if one of them is wrong.
			return nil, unsupported("send one statement at a time")
		}
		switch c {
		case '\'', '"':
			i = skipPast(sql, i+1, sql[i:i+1]) // a doubled quote starts another literal
		case '[':
			i = skipPast(sql, i+1, "]")
		case '?':
			s.placeholders = append(s.placeholders, placeholder{i, i + 1, ""})
			i++
		case ':', '@':
			end := i + 1
			for end < len(sql) && isNameByte(sql[end]) {
				end++
			}
			if end > i+1 {
				name := sql[i+1 : end]
				s.placeholders = append(s.placeholders, placeholder{i, end, name})
				s.named = true
				if !slices.Contains(s.names, name) {
					s.names = append(s.names, name)
				}
			}
			i = end
		default:
			i++
		}
	}
	if s.named && slices.ContainsFunc(s.placeholders, func(p placeholder) bool { return p.name == "" }) {
		return nil, parameterError("the statement mixes ? and named parameters")
	}
	return s, nil
}

func parameterError(format string, args ...any) error {
	return &Error{SQLState: "07002", Message: fmt.Sprintf(format, args...)}
}

// inputs returns the number of arguments that the statement needs.
func (s *statement) inputs() int {
	if s.named {
		return len(s.names)
	}
	return len(s.placeholders)
}

// arguments returns the value for each placeholder.
func (s *statement) arguments(args []driver.NamedValue) ([]driver.Value, error) {
	if len(args) != s.inputs() {
		return nil, parameterError("the statement has %d parameters, but there are %d arguments", s.inputs(), len(args))
	}
	values := make([]driver.Value, len(s.placeholders))
	if !s.named {
		for _, arg := range args {
			if arg.Name != "" {
				return nil, parameterError("the statement has no parameter named %q", arg.Name)
			}
			values[arg.Ordinal-1] = arg.Value
		}
		return values, nil
	}
	byName := make(map[string]driver.Value, len(args))
	for _, arg := range args {
		if arg.Name == "" {
			return nil, parameterError("argument %d has no name; use sql.Named", arg.Ordinal)
		}
		if !slices.Contains(s.names, arg.Name) {
			return nil, parameterError("the statement has no parameter named %q", arg.Name)
		}
		byName[arg.Name] = arg.Value
	}
	for i, p := range s.placeholders {
		value, ok := byName[p.name]
		if !ok {
			return nil, parameterError("there is no argument named %q", p.name)
		}
		values[i] = value
	}
	return values, nil
}

// bind returns the SQL text to send, and the encoded parameters. 4D rejects NULL
// as a parameter (error 1110), so NULL goes into the text.
func (s *statement) bind(args []driver.NamedValue) (sql string, count int, parameters []byte, err error) {
	values, err := s.arguments(args)
	if err != nil || len(values) == 0 {
		return s.sql, 0, nil, err
	}
	var text strings.Builder
	done := 0
	for i, p := range s.placeholders {
		text.WriteString(s.sql[done:p.start])
		done = p.end
		if values[i] == nil {
			text.WriteString("NULL")
			continue
		}
		text.WriteByte('?')
		count++
		if parameters, err = appendValue(parameters, values[i]); err != nil {
			return "", 0, nil, parameterValueError(i+1, p.name, err)
		}
	}
	text.WriteString(s.sql[done:])
	return text.String(), count, parameters, nil
}

func parameterValueError(ordinal int, name string, err error) error {
	where := fmt.Sprintf("parameter %d", ordinal)
	if name != "" {
		where = "parameter " + name
	}
	return &Error{SQLState: "22000", Message: where + ": " + err.Error()}
}
