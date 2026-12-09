package objectsql

import (
	"fmt"
	"strings"
	"testing"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	queryengine "github.com/domainry/domainry-query-sdk/query"
	"vitess.io/vitess/go/vt/sqlparser"
)

func TestObjectSQLParserBindsRepresentativePOSAggregate(t *testing.T) {
	schema := objectQueryFixture(`SELECT s.store_id AS store_id,
ROUND(SUM(CASE WHEN p.kind = :payment_kind THEN p.amount ELSE 0 END), 2) AS paid_amount,
COUNT(DISTINCT p.id) AS payment_count
FROM sale s LEFT JOIN payment p ON p.sale_id = s.record_id
WHERE s.created_at >= :from_time
GROUP BY s.store_id
HAVING SUM(p.amount) > :minimum
ORDER BY paid_amount DESC LIMIT 100`)
	schema.SourceObjects = []string{"sale", "payment"}
	schema.Parameters = []querymodel.Parameter{{Key: "payment_kind", Type: "text", Required: true}, {Key: "from_time", Type: "datetime", Required: true}, {Key: "minimum", Type: "decimal", Required: true}}
	schema.ResultSchema = []querymodel.ResultColumn{{Key: "store_id", Type: "text", Kind: "dimension"}, {Key: "paid_amount", Type: "currency", Kind: "measure", Precision: 19, Scale: 2}, {Key: "payment_count", Type: "integer", Kind: "measure"}}
	schema.JoinCardinalities = []querymodel.Cardinality{{Alias: "p", Cardinality: "one_to_many"}}
	plan, err := Compile(schema, objectQueryObjects())
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sources) != 2 || plan.Sources[0].ObjectKey != "sale" || plan.Sources[1].Alias != "p" || plan.Sources[1].JoinType != "left" {
		t.Fatalf("sources=%#v", plan.Sources)
	}
	if plan.Where == nil || plan.Having == nil || len(plan.GroupBy) != 1 || len(plan.OrderBy) != 2 || plan.OrderBy[1].Expression.FieldKey != "store_id" || plan.Limit != 100 || plan.NodeCount < 40 {
		t.Fatalf("plan=%#v", plan)
	}
	for _, field := range []string{"amount", "id", "kind", "sale_id"} {
		if !containsObjectSQLString(plan.Sources[1].Fields, field) {
			t.Fatalf("payment fields=%v missing %s", plan.Sources[1].Fields, field)
		}
	}
}

func TestObjectSQLResultSchemaDiagnosticsDistinguishAliasKindAndType(t *testing.T) {
	for _, test := range []struct {
		name, sql, key, resultType, kind, field, actual, allowed, replacement, pathSuffix string
	}{
		{name: "alias", sql: `SELECT s.id AS actual FROM sale s`, key: "expected", resultType: "text", kind: "dimension", field: "key", actual: "expected", pathSuffix: "result_schema"},
		{name: "kind", sql: `SELECT s.amount AS estimated_amount FROM sale s`, key: "estimated_amount", resultType: "currency", kind: "metric", field: "kind", actual: "metric", allowed: "dimension,measure", replacement: "measure", pathSuffix: ".kind"},
		{name: "type", sql: `SELECT s.id AS id FROM sale s`, key: "id", resultType: "phone", kind: "dimension", field: "type", actual: "phone", allowed: "text,integer,number,decimal,boolean,date,datetime,currency", pathSuffix: ".type"},
	} {
		t.Run(test.name, func(t *testing.T) {
			schema := objectQueryFixture(test.sql)
			schema.ResultSchema = []querymodel.ResultColumn{{Key: test.key, Type: test.resultType, Kind: test.kind}}
			_, err := Compile(schema, objectQueryObjects())
			planErr, ok := err.(*querymodel.PlanError)
			if !ok || planErr.Code != "backend.object_query.result_schema_invalid" || planErr.Params["field"] != test.field ||
				planErr.Params["invalid_field"] != test.field || planErr.Params["result_key"] != test.key ||
				planErr.Params["actual"] != test.actual || planErr.Params["allowed_values"] != test.allowed ||
				planErr.Params["replacement_value"] != test.replacement || !strings.HasSuffix(planErr.Path, test.pathSuffix) {
				t.Fatalf("diagnostic=%+v err=%v", planErr, err)
			}
		})
	}
}

func TestObjectSQLParserRejectsForbiddenCorpus(t *testing.T) {
	base := objectQueryFixture("")
	cases := map[string]string{
		"select star":           `SELECT * FROM sale s`,
		"multiple statements":   `SELECT s.id AS id FROM sale s; DELETE FROM sale`,
		"dml":                   `UPDATE sale SET status = 'x'`,
		"ddl":                   `DROP TABLE sale`,
		"cte":                   `WITH x AS (SELECT id FROM sale) SELECT id AS id FROM x`,
		"union":                 `SELECT s.id AS id FROM sale s UNION SELECT p.id AS id FROM payment p`,
		"subquery":              `SELECT (SELECT MAX(p.amount) FROM payment p) AS id FROM sale s`,
		"window":                `SELECT ROW_NUMBER() OVER (ORDER BY s.id) AS id FROM sale s`,
		"physical schema":       `SELECT s.id AS id FROM runtime.sale s`,
		"system table":          `SELECT s.id AS id FROM sqlite_master s`,
		"unregistered function": `SELECT ABS(s.quantity) AS id FROM sale s`,
		"unqualified field":     `SELECT id AS id FROM sale s`,
		"string literal":        `SELECT s.id AS id FROM sale s WHERE s.status = 'paid'`,
		"derived source":        `SELECT x.id AS id FROM (SELECT id FROM sale) x`,
	}
	for name, sql := range cases {
		t.Run(name, func(t *testing.T) {
			schema := base
			schema.SQL = sql
			_, err := Compile(schema, objectQueryObjects())
			if err == nil {
				t.Fatalf("accepted %s", sql)
			}
			if planErr, ok := err.(*querymodel.PlanError); !ok || !strings.HasPrefix(planErr.Code, "backend.object_query.") {
				t.Fatalf("err=%T %v", err, err)
			}
		})
	}
}

func TestObjectSQLParserNeutralizesCommentAndInjectionShapes(t *testing.T) {
	for _, sql := range []string{`SELECT s.id AS id FROM sale s -- ; DROP TABLE sale`, `SELECT s.id AS id FROM sale s /* ; DELETE FROM sale */`} {
		schema := objectQueryFixture(sql)
		plan, err := Compile(schema, objectQueryObjects())
		if err != nil || len(plan.Sources) != 1 || plan.Sources[0].ObjectKey != "sale" || len(plan.OrderBy) != 1 || plan.OrderBy[0].Expression.FieldKey != "id" {
			t.Fatalf("sql=%q plan=%#v err=%v", sql, plan, err)
		}
	}
	schema := objectQueryFixture(`SELECT s.id AS id FROM sale s; SELECT p.id AS id FROM payment p`)
	if _, err := Compile(schema, objectQueryObjects()); err == nil {
		t.Fatal("multiple statement comment bypass accepted")
	}
}

func TestSelectedParserCanRewriteEveryBaseTableAsSecureDerivedSource(t *testing.T) {
	parser := sqlparser.NewTestParser()
	statement, err := parser.Parse(`SELECT s.record_id AS sale_id, p.record_id AS payment_id FROM sale s LEFT JOIN payment p ON p.sale_id = s.record_id`)
	if err != nil {
		t.Fatal(err)
	}
	secure := map[string]string{
		"sale":    `SELECT id, sale_id AS record_id FROM sale_physical WHERE tenant_id = :__tenant`,
		"payment": `SELECT id, payment_id AS record_id, sale_id FROM payment_physical WHERE tenant_id = :__tenant`,
	}
	rewritten := map[string]bool{}
	sqlparser.Rewrite(statement, func(cursor *sqlparser.Cursor) bool {
		table, ok := cursor.Node().(sqlparser.TableName)
		if !ok {
			return true
		}
		objectKey := table.Name.String()
		trustedSQL, exists := secure[objectKey]
		if !exists {
			return true
		}
		trusted, parseErr := parser.Parse(trustedSQL)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		cursor.Replace(&sqlparser.DerivedTable{Select: trusted.(*sqlparser.Select)})
		rewritten[objectKey] = true
		return false
	}, nil)
	output := sqlparser.String(statement)
	if len(rewritten) != 2 || !strings.Contains(output, "left join") || !strings.Contains(output, "sale_physical") || !strings.Contains(output, "payment_physical") || strings.Contains(output, " from sale as ") || strings.Contains(output, " join payment as ") {
		t.Fatalf("rewritten=%v sql=%s", rewritten, output)
	}
}

func TestObjectSQLParserRejectsJoinAmplificationAndAcceptsQualifiedDuplicateFields(t *testing.T) {
	unsafe := objectQueryFixture(`SELECT SUM(s.amount) AS total FROM sale s LEFT JOIN payment p ON p.sale_id = s.record_id LIMIT 10`)
	unsafe.SourceObjects = []string{"sale", "payment"}
	unsafe.ResultSchema = []querymodel.ResultColumn{{Key: "total", Type: "currency", Kind: "measure", Precision: 19, Scale: 2}}
	unsafe.JoinCardinalities = []querymodel.Cardinality{{Alias: "p", Cardinality: "one_to_many"}}
	if _, err := Compile(unsafe, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.join_measure_amplification" {
		t.Fatalf("err=%v", err)
	}
	safe := unsafe
	safe.SQL = `SELECT COUNT(DISTINCT s.id) AS sale_count FROM sale s LEFT JOIN payment p ON p.sale_id = s.record_id WHERE s.id <> p.id LIMIT 10`
	safe.ResultSchema = []querymodel.ResultColumn{{Key: "sale_count", Type: "integer", Kind: "measure"}}
	if _, err := Compile(safe, objectQueryObjects()); err != nil {
		t.Fatal(err)
	}
	unsafe.SQL = `SELECT SUM(s.amount) AS total FROM sale s LEFT JOIN payment p ON p.sale_id = s.record_id`
	unsafe.JoinCardinalities = []querymodel.Cardinality{{Alias: "p", Cardinality: "many_to_one"}}
	if _, err := Compile(unsafe, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.join_cardinality_mismatch" {
		t.Fatalf("forged cardinality err=%v", err)
	}
}

func TestObjectSQLCompilerDerivesAuthoringContractFromSQL(t *testing.T) {
	schema := querymodel.Schema{
		SQL: `SELECT s.store_id AS store_id, COUNT(DISTINCT p.id) AS payment_count
FROM sale s LEFT JOIN payment p ON p.sale_id = s.record_id
GROUP BY s.store_id`,
	}
	plan, err := Compile(schema, objectQueryObjects())
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sources) != 2 || plan.Sources[0].ObjectKey != "sale" || plan.Sources[1].ObjectKey != "payment" || plan.Sources[1].Cardinality != "one_to_many" {
		t.Fatalf("sources=%#v", plan.Sources)
	}
	if len(plan.ResultSchema) != 2 || plan.ResultSchema[0].Key != "store_id" || plan.ResultSchema[0].Type != "text" || plan.ResultSchema[0].Kind != "dimension" ||
		plan.ResultSchema[1].Key != "payment_count" || plan.ResultSchema[1].Type != "integer" || plan.ResultSchema[1].Kind != "measure" {
		t.Fatalf("result_schema=%#v", plan.ResultSchema)
	}
	canonical, canonicalPlan, err := Canonical(schema, objectQueryObjects())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(canonical.SourceObjects, ",") != "sale,payment" || len(canonical.ResultSchema) != 2 || len(canonical.JoinCardinalities) != 0 || len(canonicalPlan.Sources) != 2 {
		t.Fatalf("canonical=%#v plan=%#v", canonical, canonicalPlan)
	}
}

func TestObjectSQLCompilerInfersReverseAndOneToOneCardinality(t *testing.T) {
	objects := objectQueryObjects()
	objects["sale_profile"] = queryengine.Object{Key: "sale_profile", Fields: []queryengine.Field{{Key: "sale_id", Type: "relation", RelationTarget: "sale", RelationCardinality: "one_to_one"}}}
	for _, test := range []struct {
		name, sql, cardinality string
	}{
		{name: "many to one", sql: `SELECT s.record_id AS sale_id FROM payment p INNER JOIN sale s ON p.sale_id = s.record_id`, cardinality: "many_to_one"},
		{name: "one to one", sql: `SELECT s.record_id AS sale_id FROM sale s LEFT JOIN sale_profile sp ON sp.sale_id = s.record_id`, cardinality: "one_to_one"},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan, err := Compile(querymodel.Schema{SQL: test.sql}, objects)
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Sources) != 2 || plan.Sources[1].Cardinality != test.cardinality {
				t.Fatalf("sources=%#v", plan.Sources)
			}
		})
	}
}

func TestObjectSQLCompilerRejectsUnprovableJoinAndSuggestsRelations(t *testing.T) {
	objects := objectQueryObjects()
	objects["payment"] = queryengine.Object{Key: "payment", Fields: []queryengine.Field{
		{Key: "sale_id", Type: "relation", RelationTarget: "sale", RelationCardinality: "many_to_one"},
		{Key: "kind", Type: "text"},
	}}
	schema := querymodel.Schema{SQL: `SELECT s.id AS sale_id FROM sale s LEFT JOIN payment p ON p.kind = s.status`}
	_, err := Compile(schema, objects)
	planErr, ok := err.(*querymodel.PlanError)
	if !ok || planErr.Code != "backend.object_query.join_cardinality_unprovable" || planErr.Params["candidate_relation_fields"] != "p.sale_id = s.record_id" {
		t.Fatalf("err=%+v", err)
	}
}

func TestObjectSQLResultOverridesBindByAliasInsteadOfArrayPosition(t *testing.T) {
	schema := querymodel.Schema{
		SQL: `SELECT s.record_id AS sale_id, s.amount AS amount FROM sale s`,
		ResultSchema: []querymodel.ResultColumn{
			{Key: "amount", Kind: "measure"},
			{Key: "sale_id", Kind: "dimension"},
		},
	}
	plan, err := Compile(schema, objectQueryObjects())
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.ResultSchema) != 2 || plan.ResultSchema[0].Key != "sale_id" || plan.ResultSchema[0].Type != "text" || plan.ResultSchema[1].Key != "amount" || plan.ResultSchema[1].Type != "currency" || plan.ResultSchema[1].Kind != "measure" {
		t.Fatalf("result_schema=%#v", plan.ResultSchema)
	}
}

func TestDiscoverSources(t *testing.T) {
	sources, err := DiscoverSources(`SELECT s.record_id AS sale_id FROM sale s LEFT JOIN payment p ON p.sale_id = s.record_id`)
	if err != nil || strings.Join(sources, ",") != "sale,payment" {
		t.Fatalf("sources=%v err=%v", sources, err)
	}
	if _, err := DiscoverSources(`SELECT x.id AS id FROM (SELECT id FROM sale) x`); err == nil {
		t.Fatal("derived source accepted")
	}
}

func TestObjectSQLParserSupportsP0ExpressionsAndDateBucket(t *testing.T) {
	schema := objectQueryFixture(`SELECT DATE_BUCKET('month', s.created_at) AS month_bucket,
FLOOR(COALESCE(SUM(CASE WHEN s.status = :status THEN s.quantity + 1 ELSE 0 END), 0) / NULLIF(COUNT(*), 0)) AS score
FROM sale s GROUP BY DATE_BUCKET('month', s.created_at) ORDER BY month_bucket LIMIT 12`)
	schema.Parameters = []querymodel.Parameter{{Key: "status", Type: "text", Required: true}}
	schema.ResultSchema = []querymodel.ResultColumn{{Key: "month_bucket", Type: "datetime", Kind: "dimension"}, {Key: "score", Type: "decimal", Kind: "measure"}}
	if _, err := Compile(schema, objectQueryObjects()); err != nil {
		t.Fatal(err)
	}
}

func TestObjectSQLCurrencyDivisionPreservesScaleAndRejectsUnsafeDimensions(t *testing.T) {
	schema := objectQueryFixture(`SELECT SUM(s.amount) / NULLIF(COUNT(*), 0) AS average_amount FROM sale s LIMIT 1`)
	schema.ResultSchema = []querymodel.ResultColumn{{Key: "average_amount", Type: "currency", Kind: "measure", Precision: 19, Scale: 2}}
	plan, err := Compile(schema, objectQueryObjects())
	if err != nil {
		t.Fatal(err)
	}
	got := plan.Projections[0].Expression
	if got.Type != "currency" || got.Precision != 19 || got.Scale != 2 || got.Operator != "/" {
		t.Fatalf("currency division type=%#v", got)
	}

	decimalDivisor := schema
	decimalDivisor.SQL = `SELECT SUM(s.amount) / NULLIF(:divisor, 0) AS average_amount FROM sale s LIMIT 1`
	decimalDivisor.Parameters = []querymodel.Parameter{{Key: "divisor", Type: "decimal", Required: true}}
	if _, err := Compile(decimalDivisor, objectQueryObjects()); err != nil {
		t.Fatalf("currency / decimal rejected: %v", err)
	}

	wrongScale := schema
	wrongScale.ResultSchema = []querymodel.ResultColumn{{Key: "average_amount", Type: "currency", Kind: "measure", Precision: 19, Scale: 3}}
	if _, err := Compile(wrongScale, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.result_schema_invalid" {
		t.Fatalf("wrong result scale err=%v", err)
	}

	for name, sql := range map[string]string{
		"currency multiply integer": `SELECT s.amount * s.quantity AS value FROM sale s LIMIT 1`,
		"currency divide currency":  `SELECT s.amount / s.amount AS value FROM sale s LIMIT 1`,
		"integer divide currency":   `SELECT s.quantity / s.amount AS value FROM sale s LIMIT 1`,
	} {
		t.Run(name, func(t *testing.T) {
			unsafe := objectQueryFixture(sql)
			unsafe.ResultSchema = []querymodel.ResultColumn{{Key: "value", Type: "currency", Kind: "measure", Precision: 19, Scale: 2}}
			if _, err := Compile(unsafe, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.type_invalid" {
				t.Fatalf("unsafe arithmetic err=%v", err)
			}
		})
	}
}

func TestObjectSQLParserEnforcesComplexityLimits(t *testing.T) {
	base := objectQueryFixture(`SELECT s.id AS id FROM sale s LIMIT 10001`)
	if _, err := Compile(base, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.limit_invalid" {
		t.Fatalf("limit err=%v", err)
	}
	base.TimeoutMilliseconds = 30001
	base.SQL = `SELECT s.id AS id FROM sale s`
	if _, err := Compile(base, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.timeout_invalid" {
		t.Fatalf("timeout err=%v", err)
	}
	base.TimeoutMilliseconds = 0
	base.SQL = strings.Repeat(" ", objectQueryMaximumLength+1)
	if _, err := Compile(base, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.length_invalid" {
		t.Fatalf("length err=%v", err)
	}
	base.SQL = `SELECT s.id AS id FROM sale s WHERE ` + strings.TrimSuffix(strings.Repeat(`s.quantity = 1 OR `, 600), " OR ")
	if _, err := Compile(base, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.complexity_exceeded" {
		t.Fatalf("node err=%v", err)
	}

	objects := map[string]queryengine.Object{}
	joins, sources := "", []string{}
	for index := range objectQueryMaximumJoins + 2 {
		key := fmt.Sprintf("object_%d", index)
		alias := fmt.Sprintf("o%d", index)
		objects[key] = queryengine.Object{Key: key, Fields: []queryengine.Field{{Key: "parent_id", Type: "text"}}}
		sources = append(sources, key)
		if index > 0 {
			joins += fmt.Sprintf(" INNER JOIN %s %s ON %s.parent_id = o0.record_id", key, alias, alias)
		}
	}
	joinSchema := querymodel.Schema{SQL: `SELECT o0.id AS id FROM object_0 o0` + joins, SourceObjects: sources, ResultSchema: []querymodel.ResultColumn{{Key: "id", Type: "integer", Kind: "dimension"}}}
	if _, err := Compile(joinSchema, objects); objectSQLValidationCode(err) != "backend.object_query.complexity_exceeded" {
		t.Fatalf("join err=%v", err)
	}

	columns, resultSchema := []string{}, []querymodel.ResultColumn{}
	for index := range objectQueryMaximumColumns + 1 {
		key := fmt.Sprintf("c%d", index)
		columns = append(columns, fmt.Sprintf("%d AS %s", index, key))
		resultSchema = append(resultSchema, querymodel.ResultColumn{Key: key, Type: "integer", Kind: "measure"})
	}
	columnSchema := querymodel.Schema{SQL: `SELECT ` + strings.Join(columns, ", ") + ` FROM sale s`, SourceObjects: []string{"sale"}, ResultSchema: resultSchema}
	if _, err := Compile(columnSchema, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.result_schema_invalid" {
		t.Fatalf("column err=%v", err)
	}
}

func TestObjectSQLParserAdmitsBoundedWideFinancialStatement(t *testing.T) {
	// Repeated period formulas are necessary because a SELECT cannot reuse a
	// sibling result alias. This remains a single bounded aggregate query.
	columns := make([]string, 40)
	results := make([]querymodel.ResultColumn, len(columns))
	for i := range columns {
		key := fmt.Sprintf("period_amount_%d", i)
		columns[i] = "SUM(CASE WHEN s.quantity >= 10 THEN s.quantity * 2 WHEN s.quantity >= 5 THEN s.quantity ELSE 0 END) AS " + key
		results[i] = querymodel.ResultColumn{Key: key, Type: "integer", Kind: "measure"}
	}
	schema := objectQueryFixture("SELECT " + strings.Join(columns, ", ") + " FROM sale s LIMIT 1")
	schema.ResultSchema = results
	plan, err := Compile(schema, objectQueryObjects())
	if err != nil {
		t.Fatal(err)
	}
	if plan.NodeCount <= 1000 || plan.NodeCount > 2000 || len(plan.Projections) != len(columns) {
		t.Fatalf("wide statement was not admitted with bounded complexity: nodes=%d", plan.NodeCount)
	}
	// The increased allowance must still reject a hostile predicate expansion.
	schema.SQL = "SELECT " + strings.Join(columns, ", ") + " FROM sale s WHERE " + strings.TrimSuffix(strings.Repeat("s.quantity = 1 OR ", 200), " OR ") + " LIMIT 1"
	if _, err := Compile(schema, objectQueryObjects()); objectSQLValidationCode(err) != "backend.object_query.complexity_exceeded" {
		t.Fatalf("oversized financial statement err=%v", err)
	}
}

func objectQueryFixture(sql string) querymodel.Schema {
	return querymodel.Schema{SQL: sql, SourceObjects: []string{"sale"}, ResultSchema: []querymodel.ResultColumn{{Key: "id", Type: "integer", Kind: "dimension"}}}
}

func objectQueryObjects() map[string]queryengine.Object {
	return map[string]queryengine.Object{
		"sale":    {Key: "sale", Fields: []queryengine.Field{{Key: "store_id", Type: "text"}, {Key: "status", Type: "text"}, {Key: "amount", Type: "currency", Precision: 19, Scale: 2}, {Key: "quantity", Type: "integer"}}},
		"payment": {Key: "payment", Fields: []queryengine.Field{{Key: "sale_id", Type: "relation", RelationTarget: "sale", RelationCardinality: "many_to_one"}, {Key: "kind", Type: "text"}, {Key: "amount", Type: "currency", Precision: 19, Scale: 2}}},
	}
}

func containsObjectSQLString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
func objectSQLValidationCode(err error) string {
	if value, ok := err.(*querymodel.PlanError); ok {
		return value.Code
	}
	return ""
}
