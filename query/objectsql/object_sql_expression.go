package objectsql

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	queryengine "github.com/domainry/domainry-query-sdk/query"
	"vitess.io/vitess/go/vt/sqlparser"
)

func (c *objectSQLCompiler) compileExpression(raw sqlparser.Expr, allowResultAlias bool) (querymodel.Expression, error) {
	switch value := raw.(type) {
	case *sqlparser.ColName:
		qualifier, fieldKey := strings.TrimSpace(value.Qualifier.Name.String()), strings.TrimSpace(value.Name.String())
		if qualifier == "" && allowResultAlias {
			if expression, ok := c.projections[fieldKey]; ok {
				return querymodel.Expression{Kind: "result", Alias: fieldKey, Type: expression.Type, Precision: expression.Precision, Scale: expression.Scale}, nil
			}
		}
		if qualifier == "" || !value.Qualifier.Qualifier.IsEmpty() {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.field_unqualified", "object_query_v1.sql", map[string]string{"field_key": fieldKey})
		}
		object, ok := c.aliases[qualifier]
		if !ok {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.alias_not_found", "object_query_v1.sql", map[string]string{"alias": qualifier})
		}
		field, ok := objectSQLField(object, fieldKey)
		if !ok {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.field_not_found", "object_query_v1.sql", map[string]string{"object": object.Key, "field_key": fieldKey})
		}
		fieldType, precision, scale := objectSQLFieldType(field)
		if fieldType == "" {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.field_type_unsupported", "object_query_v1.sql", map[string]string{"object": object.Key, "field_key": fieldKey, "type": field.Type})
		}
		return querymodel.Expression{Kind: "field", Alias: qualifier, FieldKey: fieldKey, Type: fieldType, Precision: precision, Scale: scale}, nil
	case *sqlparser.Argument:
		parameter, ok := c.parameters[strings.TrimPrefix(value.Name, ":")]
		if !ok {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.parameter_not_declared", "object_query_v1.sql", map[string]string{"parameter": value.Name})
		}
		if parameter.List {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.list_parameter_context_invalid", "object_query_v1.sql", map[string]string{"parameter": parameter.Key})
		}
		return querymodel.Expression{Kind: "parameter", Name: parameter.Key, Type: parameter.Type}, nil
	case *sqlparser.Literal:
		switch value.Type {
		case sqlparser.IntVal:
			if _, err := strconv.ParseInt(value.Val, 10, 64); err != nil {
				return querymodel.Expression{}, objectSQLPlanError("backend.object_query.literal_invalid", "object_query_v1.sql", nil)
			}
			return querymodel.Expression{Kind: "literal", Value: value.Val, ValueType: "integer", Type: "integer"}, nil
		case sqlparser.DecimalVal:
			return querymodel.Expression{Kind: "literal", Value: value.Val, ValueType: "decimal", Type: "decimal"}, nil
		default:
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.literal_forbidden", "object_query_v1.sql", nil)
		}
	case *sqlparser.NullVal:
		return querymodel.Expression{Kind: "null", Type: "null"}, nil
	case sqlparser.BoolVal:
		return querymodel.Expression{Kind: "literal", Value: strconv.FormatBool(bool(value)), ValueType: "boolean", Type: "boolean"}, nil
	case *sqlparser.BinaryExpr:
		operator := strings.TrimSpace(value.Operator.ToString())
		if operator != "+" && operator != "-" && operator != "*" && operator != "/" {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.operator_forbidden", "object_query_v1.sql", map[string]string{"operator": operator})
		}
		left, err := c.compileExpression(value.Left, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		right, err := c.compileExpression(value.Right, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		if operator != "/" {
			objectSQLCoerceCurrencyPair(&left, &right)
		}
		resultType, precision, scale, ok := objectSQLArithmeticType(operator, left, right)
		if !ok {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", map[string]string{"operator": operator})
		}
		return querymodel.Expression{Kind: "binary", Operator: operator, Arguments: []querymodel.Expression{left, right}, Type: resultType, Precision: precision, Scale: scale}, nil
	case *sqlparser.UnaryExpr:
		operator := strings.TrimSpace(value.Operator.ToString())
		if operator != "+" && operator != "-" {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.operator_forbidden", "object_query_v1.sql", map[string]string{"operator": operator})
		}
		expression, err := c.compileExpression(value.Expr, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		if !objectSQLNumericType(expression.Type) {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
		}
		return querymodel.Expression{Kind: "unary", Operator: operator, Arguments: []querymodel.Expression{expression}, Type: expression.Type, Precision: expression.Precision, Scale: expression.Scale}, nil
	case *sqlparser.ComparisonExpr:
		if value.Modifier != 0 || value.Escape != nil {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.operator_forbidden", "object_query_v1.sql", nil)
		}
		operator := strings.ToLower(strings.TrimSpace(value.Operator.ToString()))
		if operator == "in" || operator == "not in" {
			return c.compileIn(operator, value.Left, value.Right)
		}
		if !objectSQLComparisonOperator(operator) {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.operator_forbidden", "object_query_v1.sql", map[string]string{"operator": operator})
		}
		left, err := c.compileExpression(value.Left, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		right, err := c.compileExpression(value.Right, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		objectSQLCoerceCurrencyPair(&left, &right)
		if !objectSQLComparable(left.Type, right.Type) {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
		}
		return querymodel.Expression{Kind: "comparison", Operator: operator, Arguments: []querymodel.Expression{left, right}, Type: "boolean"}, nil
	case *sqlparser.BetweenExpr:
		left, err := c.compileExpression(value.Left, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		from, err := c.compileExpression(value.From, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		to, err := c.compileExpression(value.To, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		if !objectSQLComparable(left.Type, from.Type) || !objectSQLComparable(left.Type, to.Type) {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
		}
		operator := "between"
		if !value.IsBetween {
			operator = "not between"
		}
		return querymodel.Expression{Kind: "between", Operator: operator, Arguments: []querymodel.Expression{left, from, to}, Type: "boolean"}, nil
	case *sqlparser.IsExpr:
		left, err := c.compileExpression(value.Left, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		operator := strings.ToLower(strings.TrimSpace(value.Right.ToString()))
		if operator != "is null" && operator != "is not null" && operator != "is true" && operator != "is not true" && operator != "is false" && operator != "is not false" {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.operator_forbidden", "object_query_v1.sql", nil)
		}
		return querymodel.Expression{Kind: "is", Operator: operator, Arguments: []querymodel.Expression{left}, Type: "boolean"}, nil
	case *sqlparser.AndExpr:
		return c.compileLogical("and", value.Left, value.Right)
	case *sqlparser.OrExpr:
		return c.compileLogical("or", value.Left, value.Right)
	case *sqlparser.NotExpr:
		expression, err := c.compileExpression(value.Expr, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		if expression.Type != "boolean" {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
		}
		return querymodel.Expression{Kind: "not", Arguments: []querymodel.Expression{expression}, Type: "boolean"}, nil
	case *sqlparser.ExistsExpr:
		return c.compileExists(value)
	case *sqlparser.CaseExpr:
		return c.compileCase(value)
	case *sqlparser.FuncExpr:
		return c.compileFunction(value)
	case sqlparser.AggrFunc:
		return c.compileAggregate(value)
	default:
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.syntax_forbidden", "object_query_v1.sql", map[string]string{"node": fmt.Sprintf("%T", raw)})
	}
}

func (c *objectSQLCompiler) compileExists(value *sqlparser.ExistsExpr) (querymodel.Expression, error) {
	if !c.existsAllowed || value == nil || value.Subquery == nil || c.plan == nil {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.exists_forbidden", "object_query_v1.sql", nil)
	}
	selected, ok := value.Subquery.Select.(*sqlparser.Select)
	if !ok || selected.With != nil || selected.Distinct || selected.Where == nil || selected.GroupBy != nil || selected.Having != nil || len(selected.OrderBy) > 0 || selected.Limit != nil || len(selected.Windows) > 0 || selected.Lock != sqlparser.NoLock || selected.Into != nil || len(selected.From) != 1 || selected.SelectExprs == nil || len(selected.SelectExprs.Exprs) != 1 {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.exists_invalid", "object_query_v1.sql", nil)
	}
	projection, ok := selected.SelectExprs.Exprs[0].(*sqlparser.AliasedExpr)
	literal, literalOK := func() (*sqlparser.Literal, bool) {
		if !ok || !projection.As.IsEmpty() {
			return nil, false
		}
		value, valid := projection.Expr.(*sqlparser.Literal)
		return value, valid
	}()
	if !literalOK || literal.Type != sqlparser.IntVal || literal.Val != "1" {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.exists_invalid", "object_query_v1.sql", nil)
	}
	table, ok := selected.From[0].(*sqlparser.AliasedTableExpr)
	name, nameOK := func() (sqlparser.TableName, bool) {
		if !ok {
			return sqlparser.TableName{}, false
		}
		value, valid := table.Expr.(sqlparser.TableName)
		return value, valid
	}()
	alias := ""
	if ok {
		alias = strings.TrimSpace(table.As.String())
	}
	objectKey := strings.TrimSpace(name.Name.String())
	object, exists := c.objects[objectKey]
	if !ok || !nameOK || !name.Qualifier.IsEmpty() || alias == "" || len(table.Partitions) > 0 || table.Hints != nil || len(table.Columns) > 0 || !exists || len(c.declaredObjects) > 0 && !c.declaredObjects[objectKey] || c.aliases[alias].Key != "" {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.exists_source_invalid", "object_query_v1.sql", map[string]string{"object": objectKey, "alias": alias})
	}
	c.aliases[alias], c.aliasOrder[alias] = object, len(c.plan.Sources)
	previous := c.existsAllowed
	c.existsAllowed = false
	predicate, err := c.compileExpression(selected.Where.Expr, false)
	c.existsAllowed = previous
	if err != nil {
		delete(c.aliases, alias)
		delete(c.aliasOrder, alias)
		return querymodel.Expression{}, err
	}
	if predicate.Type != "boolean" {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.exists_invalid", "object_query_v1.sql", nil)
	}
	correlation, _ := c.inferJoinCardinality(predicate, alias)
	if correlation == "" {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.exists_correlation_invalid", "object_query_v1.sql", map[string]string{"alias": alias})
	}
	c.plan.Sources = append(c.plan.Sources, querymodel.Source{ObjectKey: objectKey, Alias: alias, JoinType: "exists", Cardinality: correlation})
	return querymodel.Expression{Kind: "exists", Alias: alias, Arguments: []querymodel.Expression{predicate}, Type: "boolean"}, nil
}

func (c *objectSQLCompiler) compileIn(operator string, leftRaw, rightRaw sqlparser.Expr) (querymodel.Expression, error) {
	left, err := c.compileExpression(leftRaw, false)
	if err != nil {
		return querymodel.Expression{}, err
	}
	parameterKey := ""
	switch value := rightRaw.(type) {
	case sqlparser.ListArg:
		parameterKey = strings.TrimPrefix(value.String(), "::")
	case sqlparser.ValTuple:
		if len(value) == 1 {
			if argument, ok := value[0].(*sqlparser.Argument); ok {
				parameterKey = strings.TrimPrefix(argument.Name, ":")
			}
		}
	}
	parameter, ok := c.parameters[parameterKey]
	if !ok || !parameter.List || !objectSQLComparable(left.Type, parameter.Type) {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.in_parameter_invalid", "object_query_v1.sql", map[string]string{"parameter": parameterKey})
	}
	right := querymodel.Expression{Kind: "parameter", Name: parameter.Key, Type: parameter.Type, List: true}
	return querymodel.Expression{Kind: "in", Operator: operator, Arguments: []querymodel.Expression{left, right}, Type: "boolean"}, nil
}

func (c *objectSQLCompiler) compileLogical(operator string, leftRaw, rightRaw sqlparser.Expr) (querymodel.Expression, error) {
	left, err := c.compileExpression(leftRaw, false)
	if err != nil {
		return querymodel.Expression{}, err
	}
	right, err := c.compileExpression(rightRaw, false)
	if err != nil {
		return querymodel.Expression{}, err
	}
	if left.Type != "boolean" || right.Type != "boolean" {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
	}
	return querymodel.Expression{Kind: "logical", Operator: operator, Arguments: []querymodel.Expression{left, right}, Type: "boolean"}, nil
}

func (c *objectSQLCompiler) compileCase(value *sqlparser.CaseExpr) (querymodel.Expression, error) {
	if value.Expr != nil || len(value.Whens) == 0 {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.case_invalid", "object_query_v1.sql", nil)
	}
	result := querymodel.Expression{Kind: "case"}
	for _, when := range value.Whens {
		condition, err := c.compileExpression(when.Cond, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		branch, err := c.compileExpression(when.Val, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		if condition.Type != "boolean" {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
		}
		objectSQLCoerceCaseBranch(result, &branch)
		if !objectSQLMergeExpressionType(&result, branch) {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
		}
		result.Whens = append(result.Whens, querymodel.When{Condition: condition, Value: branch})
	}
	if value.Else != nil {
		other, err := c.compileExpression(value.Else, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		objectSQLCoerceCaseBranch(result, &other)
		if !objectSQLMergeExpressionType(&result, other) {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
		}
		result.Else = &other
	}
	return result, nil
}

func (c *objectSQLCompiler) compileFunction(value *sqlparser.FuncExpr) (querymodel.Expression, error) {
	if !value.Qualifier.IsEmpty() {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.function_forbidden", "object_query_v1.sql", nil)
	}
	name := strings.ToLower(strings.TrimSpace(value.Name.String()))
	if name == "date_bucket" {
		return c.compileDateBucket(value)
	}
	if name == "contains" {
		return c.compileContains(value)
	}
	if name == "concat" {
		return c.compileConcat(value)
	}
	allowedArity := map[string][2]int{"coalesce": {2, 8}, "nullif": {2, 2}, "round": {1, 2}, "floor": {1, 1}}
	arity, ok := allowedArity[name]
	if !ok || len(value.Exprs) < arity[0] || len(value.Exprs) > arity[1] {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.function_forbidden", "object_query_v1.sql", map[string]string{"function": name})
	}
	result := querymodel.Expression{Kind: "function", Name: name}
	for _, raw := range value.Exprs {
		expression, err := c.compileExpression(raw, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		result.Arguments = append(result.Arguments, expression)
	}
	switch name {
	case "coalesce":
		result.Type, result.Precision, result.Scale = result.Arguments[0].Type, result.Arguments[0].Precision, result.Arguments[0].Scale
		for _, argument := range result.Arguments[1:] {
			if argument.Type != "null" && !objectSQLComparable(result.Type, argument.Type) {
				return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
			}
			if result.Type == "number" || argument.Type == "number" {
				result.Type, result.Precision, result.Scale = "number", 0, 0
			}
		}
	case "nullif":
		if !objectSQLComparable(result.Arguments[0].Type, result.Arguments[1].Type) {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
		}
		result.Type, result.Precision, result.Scale = result.Arguments[0].Type, result.Arguments[0].Precision, result.Arguments[0].Scale
	case "round", "floor":
		if !objectSQLNumericType(result.Arguments[0].Type) {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
		}
		result.Type, result.Precision, result.Scale = result.Arguments[0].Type, result.Arguments[0].Precision, result.Arguments[0].Scale
		if name == "floor" && result.Type == "decimal" && result.Precision > 0 {
			// FLOOR consumes the stored decimal scale and returns whole units.
			// Keeping an unscaled result prevents the next integer-yen sum from
			// treating the percentage's minor units as payable money.
			result.Type, result.Precision, result.Scale = "integer", 0, 0
		}
	}
	return result, nil
}

// CONTAINS accepts a published text field and one declared text parameter.
// The parameter is a literal substring; SQL wildcard syntax is never authored.
func (c *objectSQLCompiler) compileContains(value *sqlparser.FuncExpr) (querymodel.Expression, error) {
	if len(value.Exprs) != 2 {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.function_forbidden", "object_query_v1.sql", map[string]string{"function": "contains"})
	}
	field, err := c.compileExpression(value.Exprs[0], false)
	if err != nil {
		return querymodel.Expression{}, err
	}
	parameter, err := c.compileExpression(value.Exprs[1], false)
	if err != nil {
		return querymodel.Expression{}, err
	}
	metadata, exists := objectSQLField(c.aliases[field.Alias], field.FieldKey)
	textualField := field.Kind == "field" && exists && (metadata.Type == "text" || metadata.Type == "long_text" || metadata.Type == "email" || metadata.Type == "phone" || metadata.Type == "url")
	textualConcat := field.Kind == "function" && field.Name == "concat" && field.Type == "text"
	if (!textualField && !textualConcat) || parameter.Kind != "parameter" || parameter.Type != "text" {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", map[string]string{"function": "contains", "expected": "text field and declared text parameter"})
	}
	return querymodel.Expression{Kind: "function", Name: "contains", Type: "boolean", Arguments: []querymodel.Expression{field, parameter}}, nil
}

// CONCAT joins governed text fields and bound text parameters. Object SQL
// never accepts string literals, so every authored separator remains bound.
func (c *objectSQLCompiler) compileConcat(value *sqlparser.FuncExpr) (querymodel.Expression, error) {
	if len(value.Exprs) < 2 || len(value.Exprs) > 8 {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.function_forbidden", "object_query_v1.sql", map[string]string{"function": "concat"})
	}
	result := querymodel.Expression{Kind: "function", Name: "concat", Type: "text"}
	hasField := false
	for _, raw := range value.Exprs {
		expression, err := c.compileExpression(raw, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		valid, expressionHasField := objectSQLConcatArgument(expression)
		if !valid {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", map[string]string{"function": "concat", "expected": "text fields and declared text parameters"})
		}
		hasField = hasField || expressionHasField
		result.Arguments = append(result.Arguments, expression)
	}
	if !hasField {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", map[string]string{"function": "concat", "expected": "at least one published text field"})
	}
	return result, nil
}

// objectSQLConcatArgument permits only bound text leaves and COALESCE wrappers
// around them. This keeps authored separators bound while allowing nullable
// published fields to preserve empty-string concatenation semantics.
func objectSQLConcatArgument(expression querymodel.Expression) (bool, bool) {
	if expression.Type != "text" {
		return false, false
	}
	switch expression.Kind {
	case "field":
		return true, true
	case "parameter":
		return true, false
	case "function":
		if expression.Name != "concat" && expression.Name != "coalesce" {
			return false, false
		}
		hasField := false
		for _, argument := range expression.Arguments {
			valid, argumentHasField := objectSQLConcatArgument(argument)
			if !valid {
				return false, false
			}
			hasField = hasField || argumentHasField
		}
		return true, hasField
	default:
		return false, false
	}
}

func (c *objectSQLCompiler) compileDateBucket(value *sqlparser.FuncExpr) (querymodel.Expression, error) {
	if len(value.Exprs) != 2 {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.function_forbidden", "object_query_v1.sql", map[string]string{"function": "date_bucket"})
	}
	grain, ok := value.Exprs[0].(*sqlparser.Literal)
	if !ok || grain.Type != sqlparser.StrVal {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.date_bucket_invalid", "object_query_v1.sql", nil)
	}
	grainValue := strings.ToLower(strings.TrimSpace(grain.Val))
	if !map[string]bool{"hour": true, "day": true, "week": true, "month": true, "quarter": true, "year": true}[grainValue] {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.date_bucket_invalid", "object_query_v1.sql", map[string]string{"grain": grainValue})
	}
	expression, err := c.compileExpression(value.Exprs[1], false)
	if err != nil {
		return querymodel.Expression{}, err
	}
	if expression.Type != "date" && expression.Type != "datetime" {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
	}
	timeZone := "UTC"
	if configured := strings.TrimSpace(c.schema.TimeZone); configured != "" {
		timeZone = configured
	}
	if _, err := time.LoadLocation(timeZone); err != nil {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.timezone_invalid", "object_query_v1.time_zone", map[string]string{"timezone": timeZone})
	}
	return querymodel.Expression{Kind: "function", Name: "date_bucket", Value: grainValue, TimeZone: timeZone, Arguments: []querymodel.Expression{expression}, Type: "datetime"}, nil
}

func (c *objectSQLCompiler) compileAggregate(value sqlparser.AggrFunc) (querymodel.Expression, error) {
	name := strings.ToLower(value.AggrName())
	if !map[string]bool{"count": true, "sum": true, "avg": true, "min": true, "max": true}[name] {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.function_forbidden", "object_query_v1.sql", map[string]string{"function": name})
	}
	result := querymodel.Expression{Kind: "aggregate", Name: name, Type: "integer"}
	if distinct, ok := value.(sqlparser.DistinctableAggr); ok {
		result.Distinct = distinct.IsDistinct()
	}
	for _, raw := range value.GetArgs() {
		expression, err := c.compileExpression(raw, false)
		if err != nil {
			return querymodel.Expression{}, err
		}
		result.Arguments = append(result.Arguments, expression)
	}
	if name == "count" {
		if len(result.Arguments) > 1 || len(result.Arguments) == 0 && fmt.Sprintf("%T", value) != "*sqlparser.CountStar" {
			return querymodel.Expression{}, objectSQLPlanError("backend.object_query.function_forbidden", "object_query_v1.sql", nil)
		}
		return result, nil
	}
	if len(result.Arguments) != 1 {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.function_forbidden", "object_query_v1.sql", nil)
	}
	argument := result.Arguments[0]
	if (name == "sum" || name == "avg") && !objectSQLNumericType(argument.Type) {
		return querymodel.Expression{}, objectSQLPlanError("backend.object_query.type_invalid", "object_query_v1.sql", nil)
	}
	result.Type, result.Precision, result.Scale = argument.Type, argument.Precision, argument.Scale
	return result, nil
}

func objectSQLField(object queryengine.Object, key string) (queryengine.Field, bool) {
	if key == "tenant_id" {
		return queryengine.Field{Key: key, Type: "text"}, true
	}
	if key == "id" {
		return queryengine.Field{Key: key, Type: "integer", Unique: true}, true
	}
	if key == "record_id" {
		return queryengine.Field{Key: key, Type: "text", Unique: true}, true
	}
	if key == "created_at" || key == "updated_at" {
		return queryengine.Field{Key: key, Type: "datetime"}, true
	}
	for _, field := range object.Fields {
		if strings.TrimSpace(field.Key) == key {
			return field, true
		}
	}
	return queryengine.Field{}, false
}

func objectSQLFieldType(field queryengine.Field) (string, int, int) {
	switch strings.TrimSpace(field.Type) {
	case "text", "email", "long_text", "phone", "relation", "select", "url", "user":
		return "text", 0, 0
	case "number":
		return "number", 0, 0
	case "percent":
		precision, scale := objectSQLDecimalFieldConfig(field)
		return "decimal", precision, scale
	case "boolean", "date", "datetime", "decimal", "integer":
		return strings.TrimSpace(field.Type), 0, 0
	case "currency":
	default:
		return "", 0, 0
	}
	precision, scale := objectSQLDecimalFieldConfig(field)
	return "currency", precision, scale
}

func objectSQLDecimalFieldConfig(field queryengine.Field) (int, int) {
	precision, scale := field.Precision, int(field.Scale)
	if precision <= 0 {
		precision = 19
	}
	if scale < 0 {
		scale = 2
	}
	return precision, scale
}

func objectSQLNumericType(value string) bool {
	return value == "integer" || value == "decimal" || value == "number" || value == "percent" || value == "currency"
}
func objectSQLComparable(left, right string) bool {
	return left == right || left == "null" || right == "null" || objectSQLNumericType(left) && objectSQLNumericType(right)
}
func objectSQLComparisonOperator(value string) bool {
	return map[string]bool{"=": true, "!=": true, "<>": true, ">": true, ">=": true, "<": true, "<=": true}[value]
}

func objectSQLArithmeticType(operator string, left, right querymodel.Expression) (string, int, int, bool) {
	if !objectSQLNumericType(left.Type) || !objectSQLNumericType(right.Type) {
		return "", 0, 0, false
	}
	if left.Type == "currency" || right.Type == "currency" {
		if operator == "/" && left.Type == "currency" && (right.Type == "integer" || right.Type == "decimal") {
			return "currency", left.Precision, left.Scale, true
		}
		if operator != "+" && operator != "-" || left.Type != "currency" || right.Type != "currency" || left.Scale != right.Scale {
			return "", 0, 0, false
		}
		return "currency", max(left.Precision, right.Precision), left.Scale, true
	}
	if operator == "*" {
		if left.Type == "integer" && right.Type == "decimal" && right.Precision > 0 {
			return "decimal", min(38, right.Precision+19), right.Scale, true
		}
		if right.Type == "integer" && left.Type == "decimal" && left.Precision > 0 {
			return "decimal", min(38, left.Precision+19), left.Scale, true
		}
	}
	if left.Type == "number" || right.Type == "number" {
		return "number", 0, 0, true
	}
	if left.Type == "decimal" || right.Type == "decimal" || operator == "/" {
		return "decimal", 0, 0, true
	}
	return "integer", 0, 0, true
}

func objectSQLMergeExpressionType(target *querymodel.Expression, branch querymodel.Expression) bool {
	if target.Type == "" || target.Type == "null" {
		target.Type, target.Precision, target.Scale = branch.Type, branch.Precision, branch.Scale
		return true
	}
	if branch.Type == "null" {
		return true
	}
	if objectSQLNumericType(target.Type) && objectSQLNumericType(branch.Type) && (target.Type == "number" || branch.Type == "number") {
		target.Type, target.Precision, target.Scale = "number", 0, 0
		return true
	}
	return target.Type == branch.Type && (target.Type != "currency" || target.Scale == branch.Scale)
}

func objectSQLCoerceCurrencyPair(left, right *querymodel.Expression) {
	if left.Type == "currency" && (right.Kind == "parameter" && right.Type == "decimal" || right.Kind == "literal" && right.Value == "0") {
		right.Type, right.Precision, right.Scale = "currency", left.Precision, left.Scale
	}
	if right.Type == "currency" && (left.Kind == "parameter" && left.Type == "decimal" || left.Kind == "literal" && left.Value == "0") {
		left.Type, left.Precision, left.Scale = "currency", right.Precision, right.Scale
	}
}

func objectSQLCoerceCaseBranch(target querymodel.Expression, branch *querymodel.Expression) {
	if (target.Type == "currency" || target.Type == "decimal" && target.Precision > 0) && branch.Kind == "literal" && branch.Value == "0" {
		branch.Type, branch.Precision, branch.Scale = target.Type, target.Precision, target.Scale
	}
}
