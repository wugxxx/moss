package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dop251/goja"
	_ "modernc.org/sqlite"
)

type sqlitePort struct {
	conn       *sql.Conn
	statements map[string]*sql.Stmt
	tx         bool
}

func (s *sqlitePort) exec(statement string) error {
	_, err := s.conn.ExecContext(context.Background(), statement)
	s.trackTransaction(statement, err)
	return err
}

func (s *sqlitePort) prepare(statement string) (*sql.Stmt, error) {
	if prepared, ok := s.statements[statement]; ok {
		return prepared, nil
	}
	prepared, err := s.conn.PrepareContext(context.Background(), statement)
	if err != nil {
		return nil, err
	}
	s.statements[statement] = prepared
	return prepared, nil
}

func (s *sqlitePort) close() {
	for statement, prepared := range s.statements {
		_ = prepared.Close()
		delete(s.statements, statement)
	}
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

func (s *sqlitePort) trackTransaction(statement string, err error) {
	fields := strings.Fields(strings.TrimSpace(statement))
	if len(fields) == 0 {
		return
	}
	switch strings.ToUpper(fields[0]) {
	case "BEGIN":
		if err == nil {
			s.tx = true
		}
	case "COMMIT", "END":
		if err == nil {
			s.tx = false
		}
	case "ROLLBACK":
		s.tx = false
	}
}

func (s *sqlitePort) jsObject(vm *goja.Runtime) *goja.Object {
	database := vm.NewObject()
	_ = database.Set("exec", func(call goja.FunctionCall) goja.Value {
		if err := s.exec(call.Argument(0).String()); err != nil {
			panic(vm.NewGoError(err))
		}
		return goja.Undefined()
	})
	_ = database.Set("prepare", func(call goja.FunctionCall) goja.Value {
		prepared, err := s.prepare(call.Argument(0).String())
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return s.jsStatement(vm, prepared)
	})
	_ = database.Set("close", func(call goja.FunctionCall) goja.Value {
		// Workspace.Close owns the connection lifetime.
		return goja.Undefined()
	})
	_ = database.DefineAccessorProperty(
		"isTransaction",
		vm.ToValue(func() bool { return s.tx }),
		nil,
		goja.FLAG_FALSE,
		goja.FLAG_TRUE,
	)
	return database
}

func (s *sqlitePort) jsStatement(vm *goja.Runtime, prepared *sql.Stmt) *goja.Object {
	statement := vm.NewObject()
	_ = statement.Set("run", func(call goja.FunctionCall) goja.Value {
		result, err := prepared.ExecContext(context.Background(), sqliteParams(call)...)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		changes, _ := result.RowsAffected()
		lastInsertRowid, _ := result.LastInsertId()
		value := vm.NewObject()
		_ = value.Set("changes", changes)
		_ = value.Set("lastInsertRowid", lastInsertRowid)
		return value
	})
	_ = statement.Set("get", func(call goja.FunctionCall) goja.Value {
		rows, err := prepared.QueryContext(context.Background(), sqliteParams(call)...)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		defer rows.Close()
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				panic(vm.NewGoError(err))
			}
			return goja.Null()
		}
		value, err := sqliteRow(vm, rows)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return value
	})
	_ = statement.Set("all", func(call goja.FunctionCall) goja.Value {
		rows, err := prepared.QueryContext(context.Background(), sqliteParams(call)...)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		defer rows.Close()
		values := vm.NewArray()
		index := 0
		for rows.Next() {
			value, err := sqliteRow(vm, rows)
			if err != nil {
				panic(vm.NewGoError(err))
			}
			_ = values.Set(fmt.Sprintf("%d", index), value)
			index++
		}
		if err := rows.Err(); err != nil {
			panic(vm.NewGoError(err))
		}
		return values
	})
	return statement
}

func sqliteParams(call goja.FunctionCall) []any {
	params := make([]any, 0, len(call.Arguments))
	for _, argument := range call.Arguments {
		params = append(params, sqliteParam(argument))
	}
	return params
}

func sqliteParam(value goja.Value) any {
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return nil
	}
	exported := value.Export()
	switch item := exported.(type) {
	case int64:
		return item
	case int32:
		return int64(item)
	case int:
		return int64(item)
	case uint64:
		return item
	case uint32:
		return int64(item)
	case float64:
		return item
	case string:
		return item
	case bool:
		return item
	case []byte:
		return item
	default:
		return fmt.Sprint(exported)
	}
}

func sqliteRow(vm *goja.Runtime, rows *sql.Rows) (goja.Value, error) {
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values := make([]any, len(columns))
	destinations := make([]any, len(columns))
	for index := range values {
		destinations[index] = &values[index]
	}
	if err := rows.Scan(destinations...); err != nil {
		return nil, err
	}
	object := vm.NewObject()
	for index, column := range columns {
		if err := object.Set(column, sqliteValue(vm, values[index])); err != nil {
			return nil, err
		}
	}
	return object, nil
}

func sqliteValue(vm *goja.Runtime, value any) goja.Value {
	switch item := value.(type) {
	case nil:
		return goja.Null()
	case int64:
		return vm.ToValue(item)
	case float64:
		return vm.ToValue(item)
	case string:
		return vm.ToValue(item)
	case []byte:
		if utf8.Valid(item) {
			return vm.ToValue(string(item))
		}
		return vm.ToValue(fmt.Sprintf("%x", item))
	case bool:
		return vm.ToValue(item)
	case time.Time:
		return vm.ToValue(item.UTC().Format(time.RFC3339Nano))
	default:
		return vm.ToValue(fmt.Sprint(item))
	}
}

func randomUUID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32], nil
}

func randomHex(length int) (string, error) {
	if length < 0 || length > 1<<20 {
		return "", errors.New("random byte length is out of range")
	}
	value := make([]byte, length)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}
