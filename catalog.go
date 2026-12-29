package fourd

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

// Querier is a [*sql.DB], [*sql.Conn] or [*sql.Tx].
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// QuoteIdentifier returns the name of a table or column in brackets, as 4D needs
// it for names with spaces and for reserved words. 4D has no way to write a name
// that contains a closing bracket; it is left out, so that the result is a
// single name whatever the input.
func QuoteIdentifier(name string) string {
	return "[" + strings.NewReplacer("]", "", "\x00", "").Replace(name) + "]"
}

// Table describes a table or view.
type Table struct {
	Name      string
	View      bool
	Temporary bool
}

// Column describes a column of a table.
type Column struct {
	Name          string
	Type          string // such as INT or VARCHAR, as in sql.ColumnType.DatabaseTypeName
	Length        int64  // the most characters in a VARCHAR; otherwise 0
	Nullable      bool
	PrimaryKey    bool
	AutoIncrement bool
	AutoGenerate  bool // a UUID that 4D fills in
}

func collect[T any](ctx context.Context, q Querier, query string, args []any, fields func(*T) []any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []T
	for rows.Next() {
		var item T
		if err := rows.Scan(fields(&item)...); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

// Tables lists the tables, then the views, each by name.
func Tables(ctx context.Context, q Querier) ([]Table, error) {
	tables, err := collect(ctx, q, "SELECT TABLE_NAME, TEMPORARY FROM _USER_TABLES ORDER BY TABLE_NAME", nil,
		func(t *Table) []any { return []any{&t.Name, &t.Temporary} })
	if err != nil {
		return nil, err
	}
	views, err := collect(ctx, q, "SELECT VIEW_NAME FROM _USER_VIEWS ORDER BY VIEW_NAME", nil,
		func(t *Table) []any { t.View = true; return []any{&t.Name} })
	if err != nil {
		return nil, err
	}
	return append(tables, views...), nil
}

// The values of _USER_COLUMNS.DATA_TYPE.
var catalogTypes = map[int]string{
	1: "BOOLEAN", 2: "BYTE", 3: "SMALLINT", 4: "INT", 5: "INT64", 6: "REAL", 7: "FLOAT", 8: "DATE", 9: "TIME",
	10: "VARCHAR", 12: "PICTURE", 13: "UUID", 14: "TEXT", 18: "BLOB", 21: "OBJECT",
}

// Columns lists the columns of a table in their order. The case of the name
// does not matter. It returns ErrNoTable if there is no such table.
func Columns(ctx context.Context, q Querier, table string) ([]Column, error) {
	type row struct {
		Column
		dataType int
		length   sql.NullInt64
	}
	list, err := collect(ctx, q, "SELECT COLUMN_NAME, DATA_TYPE, DATA_LENGTH, NULLABLE, AUTOINCREMENT, AUTOGENERATE"+
		" FROM _USER_COLUMNS WHERE UPPER(TABLE_NAME) = UPPER(?) ORDER BY COLUMN_ID", []any{table},
		func(r *row) []any {
			return []any{&r.Name, &r.dataType, &r.length, &r.Nullable, &r.AutoIncrement, &r.AutoGenerate}
		})
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, &Error{SQLState: "42S02", Message: "there is no table " + QuoteIdentifier(table)}
	}
	// Neither a join nor a second condition: in the system tables, 4D 21.2 finds
	// nothing for UPPER() combined with anything else.
	type constraint struct{ id, value string }
	fields := func(c *constraint) []any { return []any{&c.id, &c.value} }
	constraints, err := collect(ctx, q, "SELECT CONSTRAINT_ID, CONSTRAINT_TYPE FROM _USER_CONSTRAINTS WHERE UPPER(TABLE_NAME) = UPPER(?)", []any{table}, fields)
	if err != nil {
		return nil, err
	}
	members, err := collect(ctx, q, "SELECT CONSTRAINT_ID, COLUMN_NAME FROM _USER_CONS_COLUMNS WHERE UPPER(TABLE_NAME) = UPPER(?)", []any{table}, fields)
	if err != nil {
		return nil, err
	}
	primary := map[string]bool{}
	for _, m := range members {
		if slices.Contains(constraints, constraint{m.id, "P"}) {
			primary[m.value] = true
		}
	}
	columns := make([]Column, len(list))
	for i, r := range list {
		r.Type = catalogTypes[r.dataType]
		if r.Type == "" {
			r.Type = "UNKNOWN"
		}
		if r.Type == "VARCHAR" {
			r.Length = r.length.Int64 / 2 // 4D counts the bytes of UTF-16
		}
		r.PrimaryKey = primary[r.Name]
		columns[i] = r.Column
	}
	return columns, nil
}
