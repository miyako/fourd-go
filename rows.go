package fourd

import (
	"context"
	"database/sql/driver"
	"io"
	"math"
	"reflect"
	"time"

	"github.com/miyako/go-fourd/internal/wire"
)

type rows struct {
	ctx     context.Context // of the query; database/sql has it cover the rows, too
	c       *conn
	columns []wire.Column
	rest    wire.Rest // nil if the server has nothing more
	page    wire.Decoder
	left    int // rows in page
	more    bool
}

var (
	_ driver.RowsColumnTypeScanType         = (*rows)(nil)
	_ driver.RowsColumnTypeDatabaseTypeName = (*rows)(nil)
	_ driver.RowsColumnTypeNullable         = (*rows)(nil)
	_ driver.RowsColumnTypeLength           = (*rows)(nil)
)

func newRows(ctx context.Context, c *conn, reply *wire.Reply) *rows {
	r := &rows{ctx: ctx, c: c, columns: reply.Columns, rest: reply.Rest}
	r.setPage(reply.First)
	return r
}

func (r *rows) setPage(page wire.Page) {
	r.page.Reset(page.Data)
	r.left = page.Rows
	r.more = page.More
}

func (r *rows) Columns() []string {
	names := make([]string, len(r.columns))
	for i := range names {
		names[i] = r.columns[i].Name
	}
	return names
}

func (r *rows) Close() error {
	r.page.Reset(nil)
	r.left, r.more = 0, false
	if r.rest != nil {
		r.rest.Close()
		r.rest = nil
	}
	return nil
}

func (r *rows) Next(dest []driver.Value) error {
	for r.left == 0 {
		if !r.more {
			return io.EOF
		}
		page, err := r.rest.Fetch(r.ctx)
		if err != nil {
			r.more = false
			return r.c.failed(err)
		}
		r.setPage(page)
	}
	r.left--
	if err := r.page.Row(r.columns, dest); err != nil {
		r.left, r.more = 0, false
		return &Error{SQLState: "HY000", Message: err.Error()}
	}
	for i, v := range dest {
		if ms, ok := v.(wire.Millis); ok {
			dest[i] = Duration(time.Duration(ms) * time.Millisecond)
		}
	}
	return nil
}

// columnType describes a wire type to database/sql.
type columnType struct {
	name      string
	scan      reflect.Type
	unlimited bool // has a length, and no limit to it
}

var (
	typeBool     = reflect.TypeFor[bool]()
	typeInt64    = reflect.TypeFor[int64]()
	typeFloat64  = reflect.TypeFor[float64]()
	typeTime     = reflect.TypeFor[time.Time]()
	typeDuration = reflect.TypeFor[Duration]()
	typeString   = reflect.TypeFor[string]()
	typeBytes    = reflect.TypeFor[[]byte]()
	typeAny      = reflect.TypeFor[any]()
)

// The names are those of 4D's SQL, except for the ones that it does not have.
var columnTypes = map[wire.Type]columnType{
	wire.Boolean:   {"BOOLEAN", typeBool, false},
	wire.Byte:      {"BYTE", typeInt64, false},
	wire.Word:      {"SMALLINT", typeInt64, false},
	wire.Long:      {"INT", typeInt64, false},
	wire.Long8:     {"INT64", typeInt64, false},
	wire.Real:      {"REAL", typeFloat64, false},
	wire.Float:     {"FLOAT", typeAny, false},
	wire.Date:      {"DATE", typeTime, false},
	wire.Timestamp: {"TIMESTAMP", typeTime, false},
	wire.Duration:  {"TIME", typeDuration, false},
	wire.Text:      {"TEXT", typeString, true},
	wire.String:    {"VARCHAR", typeString, false},
	wire.Blob:      {"BLOB", typeBytes, true},
	wire.Image:     {"PICTURE", typeBytes, true},
	wire.Object:    {"OBJECT", typeBytes, true},
}

func (r *rows) ColumnTypeScanType(i int) reflect.Type {
	return columnTypes[r.columns[i].Type].scan
}

func (r *rows) ColumnTypeDatabaseTypeName(i int) string {
	return columnTypes[r.columns[i].Type].name
}

// ColumnTypeNullable cannot tell: 4D does not say.
func (r *rows) ColumnTypeNullable(int) (nullable, ok bool) { return true, false }

// ColumnTypeLength knows no limit for texts and binary data. 4D does not tell
// the limit of a VARCHAR.
func (r *rows) ColumnTypeLength(i int) (length int64, ok bool) {
	if columnTypes[r.columns[i].Type].unlimited {
		return math.MaxInt64, true
	}
	return 0, false
}
