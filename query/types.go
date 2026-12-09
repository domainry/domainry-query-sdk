package query

type Field struct {
	Key                 string
	Type                string
	Precision           int
	Scale               int32
	Unique              bool
	RelationTarget      string
	RelationCardinality string
}

type Object struct {
	Key    string
	Fields []Field
}
