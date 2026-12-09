package objectsql

import (
	"fmt"
	"strings"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	"vitess.io/vitess/go/vt/sqlparser"
)

// DiscoverSources returns the stable Object keys named by the
// single supported FROM/JOIN tree. It does not bind fields or authorize the
// Objects; hosts use the result only to load the exact metadata that the full
// compiler subsequently validates.
func DiscoverSources(sql string) ([]string, error) {
	if len(sql) == 0 || len(sql) > objectQueryMaximumLength {
		return nil, objectSQLPlanError("backend.object_query.length_invalid", "object_query_v1.sql", nil)
	}
	statement, err := sqlparser.NewTestParser().Parse(sql)
	if err != nil {
		return nil, objectSQLPlanError("backend.object_query.parse_failed", "object_query_v1.sql", map[string]string{"reason": err.Error()})
	}
	selected, ok := statement.(*sqlparser.Select)
	if !ok || len(selected.From) != 1 {
		return nil, objectSQLPlanError("backend.object_query.source_invalid", "object_query_v1.sql.from", map[string]string{"reason": "exactly one joined SELECT source tree is required"})
	}
	result := []string{}
	seen := map[string]bool{}
	var collect func(sqlparser.TableExpr) error
	collect = func(expression sqlparser.TableExpr) error {
		switch value := expression.(type) {
		case *sqlparser.AliasedTableExpr:
			name, valid := value.Expr.(sqlparser.TableName)
			if !valid || !name.Qualifier.IsEmpty() || strings.TrimSpace(value.As.String()) == "" || len(value.Partitions) > 0 || value.Hints != nil || len(value.Columns) > 0 {
				return objectSQLPlanError("backend.object_query.source_invalid", "object_query_v1.sql.from", nil)
			}
			key := strings.TrimSpace(name.Name.String())
			if key == "" {
				return objectSQLPlanError("backend.object_query.source_invalid", "object_query_v1.sql.from", nil)
			}
			if !seen[key] {
				seen[key] = true
				result = append(result, key)
			}
			return nil
		case *sqlparser.JoinTableExpr:
			joinType := strings.ToLower(strings.TrimSpace(value.Join.ToString()))
			if joinType != "join" && joinType != "inner join" && joinType != "left join" {
				return objectSQLPlanError("backend.object_query.join_forbidden", "object_query_v1.sql.from", map[string]string{"join": joinType})
			}
			if value.Condition == nil || value.Condition.On == nil || len(value.Condition.Using) > 0 {
				return objectSQLPlanError("backend.object_query.join_invalid", "object_query_v1.sql.from", nil)
			}
			if err := collect(value.LeftExpr); err != nil {
				return err
			}
			if _, valid := value.RightExpr.(*sqlparser.AliasedTableExpr); !valid {
				return objectSQLPlanError("backend.object_query.join_invalid", "object_query_v1.sql.from", map[string]string{"node": fmt.Sprintf("%T", value.RightExpr)})
			}
			return collect(value.RightExpr)
		default:
			return objectSQLPlanError("backend.object_query.source_invalid", "object_query_v1.sql.from", map[string]string{"node": fmt.Sprintf("%T", expression)})
		}
	}
	if err := collect(selected.From[0]); err != nil {
		return nil, err
	}
	if selected.Where != nil {
		var discoveryErr error
		_ = sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
			exists, ok := node.(*sqlparser.ExistsExpr)
			if !ok || exists.Subquery == nil {
				return true, nil
			}
			subquery, valid := exists.Subquery.Select.(*sqlparser.Select)
			if !valid || len(subquery.From) != 1 {
				discoveryErr = objectSQLPlanError("backend.object_query.exists_invalid", "object_query_v1.sql", nil)
				return false, discoveryErr
			}
			discoveryErr = collect(subquery.From[0])
			return discoveryErr == nil, discoveryErr
		}, selected.Where.Expr)
		if discoveryErr != nil {
			return nil, discoveryErr
		}
	}
	if len(result) == 0 {
		return nil, &querymodel.PlanError{Code: "backend.object_query.source_objects_required", Path: "object_query_v1.sql.from"}
	}
	return result, nil
}
