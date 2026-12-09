package model

// Schema is a code-owned, restricted SELECT over published object and field
// keys. Physical storage, tenant predicates and Runtime row authorization are
// supplied by the execution host after compilation.
type Schema struct {
	SQL                 string         `json:"sql"`
	SourceObjects       []string       `json:"source_objects,omitempty"`
	Parameters          []Parameter    `json:"parameters,omitempty"`
	ResultSchema        []ResultColumn `json:"result_schema,omitempty"`
	JoinCardinalities   []Cardinality  `json:"join_cardinalities,omitempty"`
	TimeoutMilliseconds int            `json:"timeout_milliseconds,omitempty"`
	TimeZone            string         `json:"time_zone,omitempty"`
}

type Parameter struct {
	Key      string `json:"key"`
	Type     string `json:"type"`
	List     bool   `json:"list,omitempty"`
	Required bool   `json:"required,omitempty"`
	Default  any    `json:"default,omitempty"`
}

type ResultColumn struct {
	Key       string `json:"key"`
	Type      string `json:"type,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Precision int    `json:"precision,omitempty"`
	Scale     int    `json:"scale,omitempty"`
}

type Cardinality struct {
	Alias       string `json:"alias"`
	Cardinality string `json:"cardinality"`
}

// Plan is the publication-validated lowering of an SQL parser AST. It is an
// execution value, never an authoring or JSON-decoded contract.
type Plan struct {
	Sources         []Source
	Projections     []Projection
	Where           *Expression
	GroupBy         []Expression
	Having          *Expression
	OrderBy         []Order
	Limit           int
	Parameters      map[string]Parameter
	ResultSchema    []ResultColumn
	NodeCount       int
	ExplicitOrderBy bool
	ExplicitLimit   bool
}

type Source struct {
	ObjectKey   string
	Alias       string
	JoinType    string
	Cardinality string
	On          *Expression
	Fields      []string
}

type Projection struct {
	Alias      string
	Expression Expression
}

type Order struct {
	Expression Expression
	Direction  string
}

type Expression struct {
	Kind      string
	Operator  string
	Name      string
	Alias     string
	FieldKey  string
	Value     string
	ValueType string
	Type      string
	Precision int
	Scale     int
	TimeZone  string
	Distinct  bool
	List      bool
	Arguments []Expression
	Whens     []When
	Else      *Expression
}

type When struct {
	Condition Expression
	Value     Expression
}

type PlanError struct {
	Code   string
	Path   string
	Params map[string]string
}

func (e *PlanError) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + " at " + e.Path
}

func (e *PlanError) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func ObjectKeys(schema *Schema) []string {
	if schema == nil {
		return nil
	}
	return append([]string(nil), schema.SourceObjects...)
}
