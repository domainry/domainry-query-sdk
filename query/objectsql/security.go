package objectsql

import querymodel "github.com/domainry/domainry-query-sdk/model"

func SafeCrossTenantAggregatePlan(plan querymodel.Plan) bool {
	for _, projection := range plan.Projections {
		if ExpressionHasAggregate(projection.Expression) || projection.Expression.Kind == "field" && projection.Expression.FieldKey == "tenant_id" || projection.Expression.Kind == "function" && projection.Expression.Name == "date_bucket" {
			continue
		}
		return false
	}
	for _, group := range plan.GroupBy {
		if group.Kind == "field" && group.FieldKey == "tenant_id" || group.Kind == "function" && group.Name == "date_bucket" {
			continue
		}
		return false
	}
	if len(plan.GroupBy) == 0 {
		for _, projection := range plan.Projections {
			if ExpressionHasAggregate(projection.Expression) {
				return true
			}
		}
		return false
	}
	return true
}

func ExpressionHasAggregate(expression querymodel.Expression) bool {
	if expression.Kind == "aggregate" {
		return true
	}
	for _, argument := range expression.Arguments {
		if ExpressionHasAggregate(argument) {
			return true
		}
	}
	for _, when := range expression.Whens {
		if ExpressionHasAggregate(when.Condition) || ExpressionHasAggregate(when.Value) {
			return true
		}
	}
	return expression.Else != nil && ExpressionHasAggregate(*expression.Else)
}
