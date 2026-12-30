package fourd

import "testing"

func TestKind(t *testing.T) {
	for query, want := range map[string]kind{
		"":                              other,
		"SELECT a, b FROM t":            other,
		"START TRANSACTION":             start,
		"/* UPDATE */ -- x\n\tstart":    start,
		"Commit Work;":                  commit,
		"rollback":                      rollback,
		"STARTS":                        other,
		"[START]":                       other,
		"update t set a = 1":            changesRows,
		"DELETE FROM t":                 changesRows,
		"SELECT [DELETE] FROM [UPDATE]": other,

		"INSERT INTO t (a, b) VALUES (1, 2)":                  other,
		"INSERT INTO t VALUES (f(1, 2), 'a), (SELECT', ?, 3)": other,
		"INSERT INTO [SELECT] ([a, b]) /* , */ VALUES (:a)":   other,
		"INSERT INTO t (selected) VALUES ('SELECT') -- , (1)": other,
		"INSERT INTO t (a, b) VALUES (1, 2), (3, 4)":          changesRows,
		"insert into t (a) select a from u":                   changesRows,
		"INSERT INTO t (a) (SELECT a FROM u)":                 changesRows,
	} {
		if s, err := parse(query); err != nil || s.kind != want {
			t.Errorf("%s: %v, %v", query, s, err)
		}
	}
}
