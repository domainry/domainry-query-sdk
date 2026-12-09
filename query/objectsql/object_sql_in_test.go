package objectsql

import (
	"reflect"
	"testing"

	querymodel "github.com/domainry/domainry-query-sdk/model"
)

func TestObjectSQLInRequiresDeclaredTypedListParameter(t *testing.T) {
	objects := objectQueryObjects()
	for _, sql := range []string{
		`SELECT s.record_id AS sale_id FROM sale s WHERE s.status IN (:statuses) LIMIT 10`,
		`SELECT s.record_id AS sale_id FROM sale s WHERE s.status IN ::statuses LIMIT 10`,
	} {
		plan, err := Compile(querymodel.Schema{SQL: sql, Parameters: []querymodel.Parameter{{Key: "statuses", Type: "text", List: true}}}, objects)
		if err != nil {
			t.Fatalf("compile %q: %v", sql, err)
		}
		if plan.Where == nil || plan.Where.Kind != "in" || len(plan.Where.Arguments) != 2 || !plan.Where.Arguments[1].List {
			t.Fatalf("unexpected IN plan: %#v", plan.Where)
		}
	}

	invalid := []querymodel.Schema{
		{SQL: `SELECT s.record_id AS sale_id FROM sale s WHERE s.status IN ('paid') LIMIT 10`},
		{SQL: `SELECT s.record_id AS sale_id FROM sale s WHERE s.status IN (:statuses) LIMIT 10`, Parameters: []querymodel.Parameter{{Key: "statuses", Type: "text"}}},
		{SQL: `SELECT s.record_id AS sale_id FROM sale s WHERE s.status = :statuses LIMIT 10`, Parameters: []querymodel.Parameter{{Key: "statuses", Type: "text", List: true}}},
		{SQL: `SELECT s.record_id AS sale_id FROM sale s WHERE s.status IN (:statuses) LIMIT 10`, Parameters: []querymodel.Parameter{{Key: "statuses", Type: "integer", List: true}}},
	}
	for _, schema := range invalid {
		if _, err := Compile(schema, objects); err == nil {
			t.Fatalf("unsafe IN accepted: %s", schema.SQL)
		}
	}
}

func TestNormalizeListParameters(t *testing.T) {
	declarations := []querymodel.Parameter{{Key: "ids", Type: "integer", List: true, Required: true}}
	got, err := NormalizeParameters(declarations, map[string]any{"ids": []any{"1", int64(2), 3}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got["ids"], []any{int64(1), int64(2), int64(3)}) {
		t.Fatalf("normalized ids=%#v", got["ids"])
	}
	if _, err := NormalizeParameters(declarations, map[string]any{"ids": "1,2"}); err == nil {
		t.Fatal("scalar accepted as list")
	}
	if _, err := NormalizeParameters(declarations, map[string]any{"ids": []any{1, nil}}); err == nil {
		t.Fatal("null list item accepted")
	}
}
