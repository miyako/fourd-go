package fourd

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"github.com/miyako/fourd-go/internal/clib"
	"github.com/miyako/fourd-go/internal/wire"
)

// Version is the version of this driver.
const Version = "0.1.1"

func init() {
	sql.Register("fourd", &Driver{})
}

// Driver is the driver registered with database/sql under the name "fourd".
type Driver struct{}

// Open connects to the server that the DSN names. Use [sql.Open] instead.
func (d *Driver) Open(dsn string) (driver.Conn, error) {
	c, err := d.OpenConnector(dsn)
	if err != nil {
		return nil, err
	}
	return c.Connect(context.Background())
}

// OpenConnector parses the DSN; see [ParseDSN].
func (d *Driver) OpenConnector(dsn string) (driver.Connector, error) {
	config, err := ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	return NewConnector(config)
}

type connector struct {
	options wire.Options
}

// NewConnector returns a connector for [sql.OpenDB]. It checks the settings but
// does not connect.
func NewConnector(config Config) (driver.Connector, error) {
	options, err := config.options()
	if err != nil {
		return nil, err
	}
	return &connector{options}, nil
}

func (c *connector) Driver() driver.Driver { return &Driver{} }

func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	backend, err := clib.Dial(ctx, &c.options)
	if err != nil {
		return nil, connectError(err, c.options.Host, c.options.Port)
	}
	return &conn{backend: backend}, nil
}

// conn is a connection. database/sql calls its methods one at a time.
type conn struct {
	backend wire.Backend
	broken  bool // no longer usable
	inTx    bool
	failure error // what went wrong in the transaction, after which 4D has none
}

var (
	_ driver.DriverContext      = (*Driver)(nil)
	_ driver.QueryerContext     = (*conn)(nil)
	_ driver.ExecerContext      = (*conn)(nil)
	_ driver.ConnPrepareContext = (*conn)(nil)
	_ driver.ConnBeginTx        = (*conn)(nil)
	_ driver.Pinger             = (*conn)(nil)
	_ driver.SessionResetter    = (*conn)(nil)
	_ driver.Validator          = (*conn)(nil)
	_ driver.NamedValueChecker  = (*conn)(nil)
	_ driver.StmtExecContext    = (*stmt)(nil)
	_ driver.StmtQueryContext   = (*stmt)(nil)
)

// execute sends a statement. It returns driver.ErrBadConn, wrapped, only if
// nothing was sent.
func (c *conn) execute(ctx context.Context, s *statement, args []driver.NamedValue) (*wire.Reply, error) {
	text, count, parameters, err := s.bind(args)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.failure != nil {
		return nil, errTransaction(c.failure)
	}
	if c.broken || !c.backend.Alive() {
		c.broken = true
		return nil, errConnectionLost
	}
	reply, err := c.backend.Exec(ctx, text, count, parameters)
	if err != nil {
		return nil, c.failed(err)
	}
	return reply, nil
}

// failed notes whether the connection survived the error, and translates it.
func (c *conn) failed(err error) error {
	var e *wire.Error
	if !errors.As(err, &e) {
		c.broken = true // the context ended, and the connection with it
		return err
	}
	c.broken = c.broken || e.Lost
	err = newError(e)
	if c.inTx && c.failure == nil {
		// Most errors make 4D roll back and carry out what follows as if there
		// had never been a transaction. Nothing may follow, then.
		c.failure = err
	}
	return err
}

func (c *conn) exec(ctx context.Context, s *statement, args []driver.NamedValue) (driver.Result, error) {
	reply, err := c.execute(ctx, s, args)
	if err != nil {
		return nil, err
	}
	if reply.Rest != nil {
		reply.Rest.Close()
	}
	return result(max(reply.Affected, 0)), nil
}

func (c *conn) query(ctx context.Context, s *statement, args []driver.NamedValue) (driver.Rows, error) {
	reply, err := c.execute(ctx, s, args)
	if err != nil {
		return nil, err
	}
	return newRows(ctx, c, reply), nil
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	s, err := parse(query)
	if err != nil {
		return nil, err
	}
	return c.exec(ctx, s, args)
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	s, err := parse(query)
	if err != nil {
		return nil, err
	}
	return c.query(ctx, s, args)
}

func (c *conn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

// PrepareContext only parses the statement: 4D cannot prepare one without
// executing it.
func (c *conn) PrepareContext(_ context.Context, query string) (driver.Stmt, error) {
	s, err := parse(query)
	if err != nil {
		return nil, err
	}
	return &stmt{c, s}, nil
}

func (c *conn) CheckNamedValue(v *driver.NamedValue) (err error) {
	v.Value, err = checkValue(v.Value)
	return err
}

func (c *conn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *conn) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	if options.Isolation != driver.IsolationLevel(sql.LevelDefault) {
		return nil, unsupported("4D has no isolation levels; use sql.LevelDefault")
	}
	if options.ReadOnly {
		return nil, unsupported("4D has no read-only transactions")
	}
	if err := c.run(ctx, "START TRANSACTION"); err != nil {
		return nil, err
	}
	c.inTx = true
	return tx{c}, nil
}

func (c *conn) run(ctx context.Context, query string) error {
	_, err := c.exec(ctx, &statement{sql: query}, nil)
	return err
}

func (c *conn) Ping(ctx context.Context) error {
	return c.run(ctx, "SELECT TABLE_NAME FROM _USER_TABLES LIMIT 1")
}

func (c *conn) ResetSession(ctx context.Context) error {
	if c.broken || !c.backend.Alive() {
		c.broken = true
		return driver.ErrBadConn
	}
	return nil
}

func (c *conn) IsValid() bool { return !c.broken }

func (c *conn) Close() error {
	c.broken = true
	return c.backend.Close()
}

// TLSActive reports whether the connection is encrypted. Reach it with
// [sql.Conn.Raw] and an interface that has this method.
func (c *conn) TLSActive() bool { return c.backend.TLSActive() }

type tx struct{ c *conn }

func (t tx) Commit() error {
	if failure := t.c.failure; failure != nil {
		t.end("ROLLBACK TRANSACTION")
		return errTransaction(failure)
	}
	return t.end("COMMIT TRANSACTION")
}

func (t tx) Rollback() error { return t.end("ROLLBACK TRANSACTION") }

func (t tx) end(query string) error {
	t.c.inTx, t.c.failure = false, nil
	err := t.c.run(context.Background(), query)
	if err != nil {
		// Whatever state the transaction is in, nobody should inherit it.
		t.c.broken = true
	}
	return err
}

type result int64

func (r result) RowsAffected() (int64, error) { return int64(r), nil }

func (r result) LastInsertId() (int64, error) {
	return 0, unsupported("4D does not report the key of an inserted record")
}

type stmt struct {
	c *conn
	s *statement
}

func (s *stmt) Close() error  { return nil }
func (s *stmt) NumInput() int { return s.s.inputs() }

func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.c.exec(ctx, s.s, args)
}

func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.c.query(ctx, s.s, args)
}

func (s *stmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), ordinals(args))
}

func (s *stmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), ordinals(args))
}

func ordinals(args []driver.Value) []driver.NamedValue {
	named := make([]driver.NamedValue, len(args))
	for i, v := range args {
		named[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return named
}
