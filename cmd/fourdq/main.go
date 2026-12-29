// Command fourdq runs an SQL statement on a 4D server and prints the result.
//
//	fourdq [flags] [SQL]
//
// Without SQL as an argument, it reads the statement from standard input.
//
// The server comes from the environment variable FOURD_DSN, such as
//
//	fourd://Designer@localhost:19812/
//
// or from -dsn. The password belongs into FOURD_DSN or FOURD_PASSWORD rather
// than into an argument, which every user of the machine can see.
//
// The exit code is 0 for success, 1 for an SQL error, 2 for wrong usage and 3 if
// the connection or login failed.
package main

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	fourd "github.com/miyako/fourd-go"
)

const (
	exitOK = iota
	exitSQL
	exitUsage
	exitConnection
)

const usage = `Usage: fourdq [flags] [SQL]

Runs an SQL statement, from the argument or standard input, on a 4D server.

  -dsn DSN          server, such as fourd://Designer@localhost:19812/
                    (default: the environment variable FOURD_DSN)
  -format FORMAT    table, csv or jsonl (default: table)
  -tables           list tables and views
  -columns TABLE    list the columns of a table
  -version          print the version

Put the password into FOURD_DSN or FOURD_PASSWORD; other users of this machine
can see arguments.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	wrong := func(message any) int {
		fmt.Fprintf(stderr, "fourdq: %v\n", message)
		return exitUsage
	}

	flags := flag.NewFlagSet("fourdq", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dsn := flags.String("dsn", "", "")
	format := flags.String("format", "table", "")
	tables := flags.Bool("tables", false, "")
	columns := flags.String("columns", "", "")
	version := flags.Bool("version", false, "")
	switch err := flags.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		return exitOK
	case err != nil:
		fmt.Fprint(stderr, usage, "\n")
		return wrong(err)
	}
	if *version {
		fmt.Fprintln(stdout, "fourdq", fourd.Version)
		return exitOK
	}
	newPrinter := printers[*format]
	if newPrinter == nil {
		return wrong("-format must be table, csv or jsonl")
	}
	if flags.NArg() > 1 {
		return wrong("there is more than one statement; flags come first, and the SQL needs quotes")
	}
	if *tables && *columns != "" || (*tables || *columns != "") && flags.NArg() > 0 {
		return wrong("give only one of -tables, -columns and SQL")
	}

	*dsn = cmp.Or(*dsn, getenv("FOURD_DSN"))
	if *dsn == "" {
		return wrong("which server? Set FOURD_DSN or use -dsn")
	}
	config, err := fourd.ParseDSN(*dsn)
	if err != nil {
		return wrong(err)
	}
	config.Password = cmp.Or(config.Password, getenv("FOURD_PASSWORD"))
	connector, err := fourd.NewConnector(config)
	if err != nil {
		return wrong(err)
	}

	query := flags.Arg(0)
	if flags.NArg() == 0 && !*tables && *columns == "" {
		text, err := io.ReadAll(stdin)
		if err != nil {
			return wrong(err)
		}
		query = string(text)
	}
	if !*tables && *columns == "" && strings.TrimSpace(query) == "" {
		return wrong("the statement is empty")
	}

	db := sql.OpenDB(connector)
	defer db.Close()
	p := newPrinter(stdout)
	switch {
	case *tables:
		err = printTables(ctx, db, p)
	case *columns != "":
		err = printColumns(ctx, db, *columns, p)
	default:
		err = execute(ctx, db, query, p, stderr)
	}
	if err == nil {
		return exitOK
	}
	fmt.Fprintf(stderr, "fourdq: %s\n", strings.TrimPrefix(err.Error(), "fourd: "))
	if errors.Is(err, fourd.ErrConnection) || errors.Is(err, fourd.ErrLogin) {
		return exitConnection
	}
	return exitSQL
}

func execute(ctx context.Context, db *sql.DB, query string, p printer, stderr io.Writer) error {
	// The driver does not tell the number of affected rows of a query, nor the
	// rows of anything else.
	if !isSelect(query) {
		result, err := db.ExecContext(ctx, query)
		if err != nil {
			return err
		}
		n, _ := result.RowsAffected()
		fmt.Fprintf(stderr, "%d rows affected\n", n)
		return nil
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return err
	}
	if err := p.begin(names); err != nil {
		return err
	}
	values := make([]any, len(names))
	targets := make([]any, len(names))
	for i := range values {
		targets[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return err
		}
		if err := p.row(values); err != nil {
			return err
		}
	}
	// What was read before an error is printed all the same.
	return errors.Join(rows.Err(), p.end())
}

func isSelect(query string) bool {
	for {
		query = strings.TrimSpace(query)
		var found bool
		switch {
		case strings.HasPrefix(query, "--"):
			_, query, found = strings.Cut(query, "\n")
		case strings.HasPrefix(query, "/*"):
			_, query, found = strings.Cut(query[2:], "*/")
		default:
			return len(query) >= 6 && strings.EqualFold(query[:6], "SELECT")
		}
		if !found {
			return false
		}
	}
}

func printTables(ctx context.Context, db *sql.DB, p printer) error {
	list, err := fourd.Tables(ctx, db)
	if err != nil {
		return err
	}
	if err := p.begin([]string{"name", "type"}); err != nil {
		return err
	}
	for _, t := range list {
		kind := "table"
		if t.View {
			kind = "view"
		} else if t.Temporary {
			kind = "temporary table"
		}
		if err := p.row([]any{t.Name, kind}); err != nil {
			return err
		}
	}
	return p.end()
}

func printColumns(ctx context.Context, db *sql.DB, table string, p printer) error {
	list, err := fourd.Columns(ctx, db, table)
	if err != nil {
		return err
	}
	if err := p.begin([]string{"name", "type", "length", "nullable", "primary_key", "auto_increment"}); err != nil {
		return err
	}
	for _, c := range list {
		var length any
		if c.Length > 0 {
			length = c.Length
		}
		if err := p.row([]any{c.Name, c.Type, length, c.Nullable, c.PrimaryKey, c.AutoIncrement}); err != nil {
			return err
		}
	}
	return p.end()
}
