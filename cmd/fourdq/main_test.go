package main

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	fourd "github.com/miyako/go-fourd"
	"github.com/miyako/go-fourd/internal/replay"
)

// server returns the DSN of the test's recording. FOURD_TEST_DSN and
// FOURD_TEST_RECORD work as in the driver's tests.
func server(t *testing.T) string {
	t.Helper()
	file := filepath.Join("testdata", t.Name()+".txt")
	if live := os.Getenv("FOURD_TEST_DSN"); live != "" {
		if os.Getenv("FOURD_TEST_RECORD") == "" {
			return live
		}
		config, err := fourd.ParseDSN(live)
		if err != nil {
			t.Fatal(err)
		}
		address := net.JoinHostPort(config.Host, strconv.Itoa(config.Port))
		return fmt.Sprintf("fourd://Designer@127.0.0.1:%d/", replay.Record(t, file, address).Port)
	}
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("fourd://Designer@127.0.0.1:%d/", replay.Replay(t, string(text), replay.Options{}).Port)
}

func fourdq(t *testing.T, env map[string]string, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, err bytes.Buffer
	code = run(context.Background(), args, func(key string) string { return env[key] }, strings.NewReader(stdin), &out, &err)
	return code, out.String(), err.String()
}

func TestCommand(t *testing.T) {
	env := map[string]string{"FOURD_DSN": server(t)}
	for _, c := range []struct {
		stdin  string
		args   []string
		code   int
		stdout string
		stderr string // a part of it
	}{
		{"", []string{"DROP TABLE IF EXISTS T_FOURDQ"}, 0, "", "rows affected"},
		{"", []string{"CREATE TABLE T_FOURDQ ([my id] INT32 NOT NULL, name VARCHAR(20), amount REAL, born TIMESTAMP, raw BLOB, PRIMARY KEY ([my id]))"}, 0, "", "rows affected"},
		{"INSERT INTO T_FOURDQ VALUES (1, 'Ada; \"x\"', 1.5, '1815-12-10', X'00FF')", nil, 0, "", "1 rows affected"},
		{"", []string{"INSERT INTO T_FOURDQ ([my id], name) VALUES (20, 'tab\there')"}, 0, "", "1 rows affected"},
		{"-- all of it\nselect * from T_FOURDQ order by [my id]", nil, 0,
			"my id  name       amount  born        raw\n" +
				"-----  ---------  ------  ----------  ---------\n" +
				"    1  Ada; \"x\"      1.5  1815-12-10  (2 bytes)\n" +
				"   20  tab\\there    NULL  NULL        NULL\n", ""},
		{"", []string{"-format", "csv", "SELECT * FROM T_FOURDQ ORDER BY [my id]"}, 0,
			"my id,name,amount,born,raw\n1,\"Ada; \"\"x\"\"\",1.5,1815-12-10,AP8=\n20,tab\there,,,\n", ""},
		{"", []string{"-format=jsonl", "SELECT * FROM T_FOURDQ ORDER BY [my id]"}, 0,
			`{"my id":1,"name":"Ada; \"x\"","amount":1.5,"born":"1815-12-10","raw":"AP8="}` + "\n" +
				`{"my id":20,"name":"tab\there","amount":null,"born":null,"raw":null}` + "\n", ""},
		{"", []string{"-format", "csv", "-columns", "t_fourdq"}, 0, "name,type,length,nullable,primary_key,auto_increment\n" +
			"my id,INT,,false,true,false\nname,VARCHAR,20,true,false,false\namount,REAL,,true,false,false\nborn,DATE,,true,false,false\nraw,BLOB,,true,false,false\n", ""},
		{"", []string{"-tables"}, 0, "name      type\n--------  -----\nT_FOURDQ  table\nTypes     table\n", ""},
		{"", []string{"-columns", "missing"}, 1, "", "there is no table [missing]"},
		{"", []string{"SELEC"}, 1, "", "fourdq: Failed to parse statement. (syntax error"},
		{"", []string{"DROP TABLE T_FOURDQ"}, 0, "", "rows affected"},
	} {
		code, stdout, stderr := fourdq(t, env, c.stdin, c.args...)
		if code != c.code || stdout != c.stdout || !strings.Contains(stderr, c.stderr) || c.stderr == "" && stderr != "" {
			t.Errorf("%s%q: %d\n%s%s", c.stdin, c.args, code, stdout, stderr)
		}
	}
}

func TestUsage(t *testing.T) {
	const dsn = "fourd://nobody:confidential@127.0.0.1:1/"
	for _, c := range []struct {
		dsn    string
		args   []string
		code   int
		output string
	}{
		{"", []string{"-help"}, 0, "Usage"},
		{"", []string{"-version"}, 0, "fourdq " + fourd.Version},
		{"", []string{"-nonsense"}, 2, "Usage"},
		{"", []string{"SELECT"}, 2, "FOURD_DSN"},
		{"mysql://nobody:confidential@h/", []string{"SELECT"}, 2, "invalid DSN"},
		{dsn, []string{"-format", "xml", "SELECT"}, 2, "jsonl"},
		{dsn, []string{"SELECT", "-tables"}, 2, "flags come first"},
		{dsn, []string{"-tables", "SELECT"}, 2, "only one"},
		{dsn, []string{"-tables", "-columns", "x"}, 2, "only one"},
		{dsn, nil, 2, "empty"},
		{dsn, []string{" "}, 2, "empty"},
		{dsn, []string{"SELECT"}, 3, "cannot connect to 127.0.0.1:1"},
		{"", []string{"-dsn", dsn, "SELECT"}, 3, "cannot connect"},
	} {
		code, stdout, stderr := fourdq(t, map[string]string{"FOURD_DSN": c.dsn}, "", c.args...)
		if code != c.code || !strings.Contains(stdout+stderr, c.output) || strings.Contains(stdout+stderr, "confidential") {
			t.Errorf("%q: %d %s%s", c.args, code, stdout, stderr)
		}
	}
}

// The password from the environment, which 4D rejects.
func TestPassword(t *testing.T) {
	dsn := strings.Replace(server(t), "Designer", "nobody", 1)
	code, _, stderr := fourdq(t, map[string]string{"FOURD_DSN": dsn, "FOURD_PASSWORD": "secret"}, "", "SELECT")
	if code != 3 || !strings.Contains(stderr, "wrong user name or password") {
		t.Error(code, stderr)
	}
}

func TestText(t *testing.T) {
	for want, v := range map[string]any{
		"0.1": 0.1, "1e+300": 1e300, "+Inf": math.Inf(1), "true": true, "-3": int64(-3),
		"2024-02-29": time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC), "2024-02-29T01:02:03.004": time.Date(2024, 2, 29, 1, 2, 3, 4e6, time.UTC),
		"26:00:00": fourd.Duration(26 * time.Hour),
	} {
		if got := text(v); got != want {
			t.Errorf("%v is %q", v, got)
		}
	}
}

func TestIsSelect(t *testing.T) {
	for query, want := range map[string]bool{
		"select 1": true, " \n-- x\n/* y */ SELECT": true, "-- select": false, "/* select": false, "INSERT INTO T SELECT": false, "": false,
	} {
		if isSelect(query) != want {
			t.Error(query)
		}
	}
}
