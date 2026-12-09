package objectsql

import (
	"testing"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	queryengine "github.com/domainry/domainry-query-sdk/query"
)

func TestObjectSQLConcatBuildsGovernedContainsExpression(t *testing.T) {
	objects := map[string]queryengine.Object{"employee": {Key: "employee", Fields: []queryengine.Field{
		{Key: "last_name", Type: "text"}, {Key: "first_name", Type: "text"}, {Key: "sequence", Type: "integer"},
	}}}
	schema := querymodel.Schema{
		SQL: "SELECT e.record_id AS employee_id FROM employee e WHERE " +
			"CONTAINS(CONCAT(e.last_name, :space, e.first_name), :name) ORDER BY employee_id",
		Parameters: []querymodel.Parameter{{Key: "space", Type: "text"}, {Key: "name", Type: "text"}},
	}
	plan, err := Compile(schema, objects)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Where == nil || plan.Where.Name != "contains" || len(plan.Where.Arguments) != 2 {
		t.Fatalf("contains=%+v", plan.Where)
	}
	concat := plan.Where.Arguments[0]
	if concat.Kind != "function" || concat.Name != "concat" || concat.Type != "text" || len(concat.Arguments) != 3 ||
		concat.Arguments[0].FieldKey != "last_name" || concat.Arguments[1].Name != "space" ||
		concat.Arguments[2].FieldKey != "first_name" {
		t.Fatalf("concat=%+v", concat)
	}
	if len(plan.Sources) != 1 || !containsObjectSQLString(plan.Sources[0].Fields, "last_name") ||
		!containsObjectSQLString(plan.Sources[0].Fields, "first_name") {
		t.Fatalf("sources=%+v", plan.Sources)
	}
}

func TestObjectSQLConcatAllowsBoundCoalesceForNullableText(t *testing.T) {
	objects := map[string]queryengine.Object{"employee": {Key: "employee", Fields: []queryengine.Field{
		{Key: "last_name_kana", Type: "text"}, {Key: "first_name_kana", Type: "text"},
	}}}
	schema := querymodel.Schema{
		SQL: "SELECT e.record_id AS employee_id FROM employee e WHERE " +
			"CONTAINS(CONCAT(COALESCE(e.last_name_kana, :empty_text), COALESCE(e.first_name_kana, :empty_text)), :name) ORDER BY employee_id",
		Parameters: []querymodel.Parameter{{Key: "empty_text", Type: "text"}, {Key: "name", Type: "text"}},
	}
	plan, err := Compile(schema, objects)
	if err != nil {
		t.Fatal(err)
	}
	concat := plan.Where.Arguments[0]
	if len(concat.Arguments) != 2 || concat.Arguments[0].Name != "coalesce" ||
		concat.Arguments[1].Name != "coalesce" {
		t.Fatalf("concat=%+v", concat)
	}
}

func TestObjectSQLConcatRejectsUnsafeShapes(t *testing.T) {
	objects := map[string]queryengine.Object{"employee": {Key: "employee", Fields: []queryengine.Field{
		{Key: "last_name", Type: "text"}, {Key: "sequence", Type: "integer"},
	}}}
	parameters := []querymodel.Parameter{{Key: "left", Type: "text"}, {Key: "right", Type: "text"}, {Key: "name", Type: "text"}}
	for _, expression := range []string{
		"CONCAT(e.last_name)",
		"CONCAT(e.last_name, e.sequence)",
		"CONCAT(:left, :right)",
		"CONCAT(e.last_name, ' ')",
		"evil.CONCAT(e.last_name, :right)",
		"CONCAT(NULLIF(e.last_name, :left), :right)",
	} {
		t.Run(expression, func(t *testing.T) {
			schema := querymodel.Schema{SQL: "SELECT e.record_id AS employee_id FROM employee e WHERE CONTAINS(" + expression + ", :name) ORDER BY employee_id", Parameters: parameters}
			if _, err := Compile(schema, objects); err == nil {
				t.Fatalf("accepted %s", expression)
			}
		})
	}
}
