package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/sqlite"
)

func TestSQLiteTransactionRollback(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, ":memory:", sqlite.OpenOptions{})
	if err != nil {
		t.Fatalf("open MyGo SQLite: %v", err)
	}
	defer db.Close()

	if _, err := db.Execute(ctx, "CREATE TABLE fixture (id INTEGER PRIMARY KEY, title TEXT NOT NULL)"); err != nil {
		t.Fatalf("create fixture table: %v", err)
	}
	_, transactionErr := db.Transaction(ctx, []sqlite.Statement{
		{SQL: "INSERT INTO fixture (id, title) VALUES (1, 'synthetic first')"},
		{SQL: "INSERT INTO missing_table (id) VALUES (2)"},
	})
	if transactionErr == nil {
		t.Fatal("transaction unexpectedly committed")
	}
	rows, err := db.Query(ctx, "SELECT id FROM fixture")
	if err != nil {
		t.Fatalf("query fixture after rollback: %v", err)
	}
	if len(rows.Values) != 0 {
		t.Fatalf("rollback left %d row(s): %#v", len(rows.Values), rows.Values)
	}
	t.Logf("rollback confirmed after expected error: %v", transactionErr)
}

func TestSQLiteCLITransactionRollback(t *testing.T) {
	sqlite3, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skipf("sqlite3 CLI unavailable: %v", err)
	}
	database := filepath.Join(t.TempDir(), "disposable-rollback.sqlite3")
	run := func(script string) ([]byte, error) {
		command := exec.Command(sqlite3, "-bail", database)
		command.Stdin = strings.NewReader(script)
		return command.CombinedOutput()
	}
	if output, err := run("CREATE TABLE fixture (id INTEGER PRIMARY KEY, title TEXT NOT NULL);"); err != nil {
		t.Fatalf("create fixture: %v: %s", err, output)
	}
	output, err := run(`BEGIN IMMEDIATE;
INSERT INTO fixture (id, title) VALUES (1, 'synthetic first');
INSERT INTO missing_table (id) VALUES (2);
COMMIT;
`)
	if err == nil {
		t.Fatalf("transaction unexpectedly succeeded: %s", output)
	}
	countOutput, err := run("SELECT count(*) FROM fixture;")
	if err != nil {
		t.Fatalf("count fixture after rollback: %v: %s", err, countOutput)
	}
	if strings.TrimSpace(string(countOutput)) != "0" {
		t.Fatalf("rollback left rows, count output: %q", countOutput)
	}
	t.Logf("offline SQLite CLI rollback confirmed after expected error: %s", strings.TrimSpace(string(output)))
}
