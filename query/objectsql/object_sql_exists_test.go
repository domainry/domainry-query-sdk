package objectsql

import (
	"reflect"
	"testing"

	querymodel "github.com/domainry/domainry-query-sdk/model"
)

func TestObjectSQLRestrictedExistsCompilesCorrelatedSecuredSource(t *testing.T) {
	sql := `SELECT s.record_id AS sale_id FROM sale s WHERE EXISTS (SELECT 1 FROM payment p WHERE p.sale_id = s.record_id AND p.kind IN (:kinds)) ORDER BY sale_id LIMIT 10`
	schema := querymodel.Schema{SQL: sql, Parameters: []querymodel.Parameter{{Key: "kinds", Type: "text", List: true}}}
	plan, err := Compile(schema, objectQueryObjects())
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sources) != 2 || plan.Sources[1].JoinType != "exists" || plan.Sources[1].Alias != "p" || !reflect.DeepEqual(plan.Sources[1].Fields, []string{"kind", "sale_id"}) {
		t.Fatalf("exists source=%#v", plan.Sources)
	}
	if plan.Where == nil || plan.Where.Kind != "exists" || plan.Where.Alias != "p" || len(plan.Where.Arguments) != 1 {
		t.Fatalf("exists expression=%#v", plan.Where)
	}
	discovered, err := DiscoverSources(sql)
	if err != nil || !reflect.DeepEqual(discovered, []string{"sale", "payment"}) {
		t.Fatalf("discovered=%v err=%v", discovered, err)
	}
}

func TestObjectSQLRestrictedExistsRejectsArbitrarySubqueryShapes(t *testing.T) {
	for _, sql := range []string{
		`SELECT s.record_id AS sale_id FROM sale s WHERE EXISTS (SELECT p.record_id FROM payment p WHERE p.sale_id = s.record_id) LIMIT 10`,
		`SELECT s.record_id AS sale_id FROM sale s WHERE EXISTS (SELECT 1 FROM payment p) LIMIT 10`,
		`SELECT s.record_id AS sale_id FROM sale s WHERE EXISTS (SELECT 1 FROM payment p WHERE p.kind = s.status) LIMIT 10`,
		`SELECT EXISTS (SELECT 1 FROM payment p WHERE p.sale_id = s.record_id) AS matched FROM sale s LIMIT 10`,
		`SELECT s.record_id AS sale_id FROM sale s WHERE EXISTS (SELECT 1 FROM payment p WHERE EXISTS (SELECT 1 FROM sale x WHERE x.record_id = p.sale_id)) LIMIT 10`,
	} {
		if _, err := Compile(querymodel.Schema{SQL: sql}, objectQueryObjects()); err == nil {
			t.Fatalf("unsafe EXISTS accepted: %s", sql)
		}
	}
}
