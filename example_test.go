package fourd_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	fourd "github.com/miyako/fourd-go"
)

func Example() {
	db, err := sql.Open("fourd", "fourd://Designer:password@localhost:19812/")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, "SELECT id, name, born FROM People WHERE name LIKE ?", "A%")
	if err != nil {
		log.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var name string
		var born sql.NullTime
		if err := rows.Scan(&id, &name, &born); err != nil {
			log.Fatal(err)
		}
		fmt.Println(id, name, born.Time.Format(time.DateOnly))
	}
	if err := rows.Err(); err != nil {
		log.Fatal(err)
	}
}

func ExampleNewConnector() {
	// A password need not be encoded here, as it must be in a DSN.
	connector, err := fourd.NewConnector(fourd.Config{Host: "db.example.com", User: "Designer", Password: "p@ss/word?"})
	if err != nil {
		log.Fatal(err)
	}
	db := sql.OpenDB(connector) // connects when it needs to
	defer db.Close()
}

func ExampleParseDSN() {
	config, err := fourd.ParseDSN("fourd://Designer:p%40ss@db.example.com/?page_size=500")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(config.Host, config.Password, config.PageSize)
	fmt.Println(config)
	// Output:
	// db.example.com p@ss 500
	// fourd://Designer:***@db.example.com/?page_size=500
}

func ExampleQuoteIdentifier() {
	fmt.Println("SELECT * FROM " + fourd.QuoteIdentifier("Order Lines"))
	// Output: SELECT * FROM [Order Lines]
}

func ExampleError() {
	var db *sql.DB // from sql.Open

	insert := func() error {
		_, err := db.Exec("INSERT INTO People (id, name) VALUES (:id, :name)", sql.Named("id", 1), sql.Named("name", "Ada"))
		if errors.Is(err, fourd.ErrDuplicate) {
			return errors.New("there is such a person already")
		}
		var e *fourd.Error
		if errors.As(err, &e) {
			log.Print(e.Code, e.SQLState, e.Message)
		}
		return err
	}
	_ = insert
}
