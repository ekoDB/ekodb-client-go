// Package ekodb provides a Go client for ekoDB
package ekodb

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// ValidFieldTypes lists the field type names the server accepts for a schema's
// field_type. The server compares them in exact case, so these are the spellings
// that go on the wire.
var ValidFieldTypes = []string{
	"String", "Integer", "Float", "Boolean", "DateTime", "UUID", "Array", "Object",
	"Decimal", "Bytes", "Null", "Number", "Set", "Vector", "Binary", "Duration",
}

// NormalizeFieldType returns the server's exact spelling of fieldType, matching
// the name in any casing ("string", "STRING" and "String" all give "String"). It
// returns an error naming the valid types when fieldType is not one of
// ValidFieldTypes.
func NormalizeFieldType(fieldType string) (string, error) {
	for _, valid := range ValidFieldTypes {
		if strings.EqualFold(fieldType, valid) {
			return valid, nil
		}
	}
	return "", fmt.Errorf("invalid field type %q: must be one of %s (any casing)",
		fieldType, strings.Join(ValidFieldTypes, ", "))
}

// VectorIndexAlgorithm represents the vector index algorithm
type VectorIndexAlgorithm string

const (
	// VectorIndexFlat represents simple flat index (brute force)
	VectorIndexFlat VectorIndexAlgorithm = "flat"
	// VectorIndexHNSW represents Hierarchical Navigable Small World
	VectorIndexHNSW VectorIndexAlgorithm = "hnsw"
	// VectorIndexIVF represents Inverted File Index
	VectorIndexIVF VectorIndexAlgorithm = "ivf"
)

// DistanceMetric represents the distance metric for vector similarity
type DistanceMetric string

const (
	// DistanceMetricCosine represents cosine similarity
	DistanceMetricCosine DistanceMetric = "cosine"
	// DistanceMetricEuclidean represents euclidean distance
	DistanceMetricEuclidean DistanceMetric = "euclidean"
	// DistanceMetricDotProduct represents dot product
	DistanceMetricDotProduct DistanceMetric = "dotproduct"
)

// IndexConfig represents index configuration for a field
type IndexConfig struct {
	Type           string                `json:"type"`
	Language       *string               `json:"language,omitempty"`
	Analyzer       *string               `json:"analyzer,omitempty"`
	Algorithm      *VectorIndexAlgorithm `json:"algorithm,omitempty"`
	Metric         *DistanceMetric       `json:"metric,omitempty"`
	M              *int                  `json:"m,omitempty"`
	EfConstruction *int                  `json:"ef_construction,omitempty"`
	EfSearch       *int                  `json:"ef_search,omitempty"`
	Dimension      *int                  `json:"dimension,omitempty"`
}

// FieldTypeSchema represents field type schema with constraints
type FieldTypeSchema struct {
	FieldType string        `json:"field_type"`
	Default   interface{}   `json:"default,omitempty"`
	Unique    bool          `json:"unique,omitempty"`
	Required  bool          `json:"required,omitempty"`
	Enums     []interface{} `json:"enums,omitempty"`
	Max       interface{}   `json:"max,omitempty"`
	Min       interface{}   `json:"min,omitempty"`
	Regex     *string       `json:"regex,omitempty"`
	Index     *IndexConfig  `json:"index,omitempty"`
}

// Schema represents a collection schema
type Schema struct {
	Fields       map[string]FieldTypeSchema `json:"fields"`
	Version      *int                       `json:"version,omitempty"`
	CreatedAt    *string                    `json:"created_at,omitempty"`
	LastModified *string                    `json:"last_modified,omitempty"`
	BypassRipple *bool                      `json:"bypass_ripple,omitempty"`
}

// CollectionMetadata represents collection metadata with analytics
type CollectionMetadata struct {
	Collection Schema      `json:"collection"`
	Analytics  interface{} `json:"analytics,omitempty"`
}

// FieldTypeSchemaBuilder provides a fluent API for building field type schemas
type FieldTypeSchemaBuilder struct {
	schema FieldTypeSchema
}

// NewFieldTypeSchemaBuilder creates a new FieldTypeSchemaBuilder. A name in
// ValidFieldTypes is accepted in any casing and stored in the server's exact
// spelling. A name that is not valid is stored unchanged, because this
// constructor has no error to return (its signature is public API);
// CreateCollection then refuses the schema before sending a request. Use
// NewFieldTypeSchemaBuilderChecked to be told at construction time.
func NewFieldTypeSchemaBuilder(fieldType string) *FieldTypeSchemaBuilder {
	if normalized, err := NormalizeFieldType(fieldType); err == nil {
		fieldType = normalized
	}
	return &FieldTypeSchemaBuilder{
		schema: FieldTypeSchema{
			FieldType: fieldType,
		},
	}
}

// NewFieldTypeSchemaBuilderChecked is NewFieldTypeSchemaBuilder with an error
// for a name that is not in ValidFieldTypes (in any casing). No request is made.
func NewFieldTypeSchemaBuilderChecked(fieldType string) (*FieldTypeSchemaBuilder, error) {
	normalized, err := NormalizeFieldType(fieldType)
	if err != nil {
		return nil, err
	}
	return NewFieldTypeSchemaBuilder(normalized), nil
}

// Required sets the field as required
func (fb *FieldTypeSchemaBuilder) Required() *FieldTypeSchemaBuilder {
	fb.schema.Required = true
	return fb
}

// Unique sets the field as unique
func (fb *FieldTypeSchemaBuilder) Unique() *FieldTypeSchemaBuilder {
	fb.schema.Unique = true
	return fb
}

// DefaultValue sets a default value
func (fb *FieldTypeSchemaBuilder) DefaultValue(value interface{}) *FieldTypeSchemaBuilder {
	fb.schema.Default = value
	return fb
}

// Enums sets enum values
func (fb *FieldTypeSchemaBuilder) Enums(values []interface{}) *FieldTypeSchemaBuilder {
	fb.schema.Enums = values
	return fb
}

// Range sets min/max range
func (fb *FieldTypeSchemaBuilder) Range(min, max interface{}) *FieldTypeSchemaBuilder {
	fb.schema.Min = min
	fb.schema.Max = max
	return fb
}

// Pattern sets regex pattern
func (fb *FieldTypeSchemaBuilder) Pattern(regex string) *FieldTypeSchemaBuilder {
	fb.schema.Regex = &regex
	return fb
}

// TextIndex adds a text index
func (fb *FieldTypeSchemaBuilder) TextIndex(language string) *FieldTypeSchemaBuilder {
	fb.schema.Index = &IndexConfig{
		Type:     "text",
		Language: &language,
	}
	return fb
}

// VectorIndex adds a vector index
func (fb *FieldTypeSchemaBuilder) VectorIndex(algorithm VectorIndexAlgorithm, metric DistanceMetric, m, efConstruction int, efSearch ...int) *FieldTypeSchemaBuilder {
	fb.schema.Index = &IndexConfig{
		Type:           "vector",
		Algorithm:      &algorithm,
		Metric:         &metric,
		M:              &m,
		EfConstruction: &efConstruction,
	}
	if len(efSearch) > 0 {
		fb.schema.Index.EfSearch = &efSearch[0]
	}
	return fb
}

// Dimension fixes the vector length the field's vector index enforces from the
// first write. Call it after VectorIndex; on a field without a vector index it
// does nothing. The server refuses a dimension that is not a positive integer.
func (fb *FieldTypeSchemaBuilder) Dimension(dimension int) *FieldTypeSchemaBuilder {
	if fb.schema.Index != nil && fb.schema.Index.Type == "vector" {
		fb.schema.Index.Dimension = &dimension
	}
	return fb
}

// BTreeIndex adds a B-tree index
func (fb *FieldTypeSchemaBuilder) BTreeIndex() *FieldTypeSchemaBuilder {
	fb.schema.Index = &IndexConfig{
		Type: "btree",
	}
	return fb
}

// HashIndex adds a hash index
func (fb *FieldTypeSchemaBuilder) HashIndex() *FieldTypeSchemaBuilder {
	fb.schema.Index = &IndexConfig{
		Type: "hash",
	}
	return fb
}

// Build builds the final FieldTypeSchema
func (fb *FieldTypeSchemaBuilder) Build() FieldTypeSchema {
	return fb.schema
}

// SchemaBuilder provides a fluent API for building collection schemas
type SchemaBuilder struct {
	schema Schema
}

// NewSchemaBuilder creates a new SchemaBuilder
func NewSchemaBuilder() *SchemaBuilder {
	version := 1
	bypassRipple := true
	return &SchemaBuilder{
		schema: Schema{
			Fields:       make(map[string]FieldTypeSchema),
			Version:      &version,
			BypassRipple: &bypassRipple,
		},
	}
}

// AddField adds a field to the schema
func (sb *SchemaBuilder) AddField(name string, field FieldTypeSchema) *SchemaBuilder {
	sb.schema.Fields[name] = field
	return sb
}

// BypassRipple sets bypass_ripple flag
func (sb *SchemaBuilder) BypassRipple(bypass bool) *SchemaBuilder {
	sb.schema.BypassRipple = &bypass
	return sb
}

// Version sets schema version
func (sb *SchemaBuilder) Version(version int) *SchemaBuilder {
	sb.schema.Version = &version
	return sb
}

// Build builds the final Schema
func (sb *SchemaBuilder) Build() Schema {
	return sb.schema
}

// CreateCollection creates a collection with schema. Every field's FieldType is
// checked first: a name in any casing of ValidFieldTypes is sent in the server's
// exact spelling, and an unknown name returns an error before any request.
func (c *Client) CreateCollection(collection string, schema Schema) error {
	if schema.Fields != nil {
		fields := make(map[string]FieldTypeSchema, len(schema.Fields))
		for name, field := range schema.Fields {
			normalized, err := NormalizeFieldType(field.FieldType)
			if err != nil {
				return fmt.Errorf("field %q: %w", name, err)
			}
			field.FieldType = normalized
			fields[name] = field
		}
		schema.Fields = fields
	}
	endpoint := fmt.Sprintf("/api/collections/%s", url.PathEscape(collection))
	_, err := c.makeRequest("POST", endpoint, schema)
	return err
}

// GetCollection gets collection metadata and schema
func (c *Client) GetCollection(collection string) (*CollectionMetadata, error) {
	endpoint := fmt.Sprintf("/api/collections/%s", url.PathEscape(collection))

	data, err := c.makeRequest("GET", endpoint, nil)
	if err != nil {
		return nil, err
	}

	var metadata CollectionMetadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return nil, err
	}

	return &metadata, nil
}

// GetSchema gets collection schema
func (c *Client) GetSchema(collection string) (*Schema, error) {
	metadata, err := c.GetCollection(collection)
	if err != nil {
		return nil, err
	}

	return &metadata.Collection, nil
}

// SchemaConstraintUpdate is one field's entry in an UpdateSchemaConstraints
// request. Every attribute is a pointer so only the ones the caller set are
// serialized; an unset attribute is omitted from the JSON body. What the
// server does with an omitted attribute is described on
// UpdateSchemaConstraints: current servers require Unique, Required and Enums
// on every update and clear Max, Min and Regex when they are unset.
//
// Enums is a pointer to a slice so its three states stay distinct on the wire:
// nil omits the key, a pointer to an empty slice sends "enums":[] (clearing the
// field's enums), and a pointer to values sends them. Build it with EnumValues.
type SchemaConstraintUpdate struct {
	FieldType *string        `json:"field_type,omitempty"`
	Default   interface{}    `json:"default,omitempty"`
	Unique    *bool          `json:"unique,omitempty"`
	Required  *bool          `json:"required,omitempty"`
	Enums     *[]interface{} `json:"enums,omitempty"`
	Max       *float64       `json:"max,omitempty"`
	Min       *float64       `json:"min,omitempty"`
	Regex     *string        `json:"regex,omitempty"`
}

// EnumValues returns a SchemaConstraintUpdate.Enums value holding values.
// With no arguments it returns a pointer to an empty slice, which is sent as
// "enums":[] and clears the field's enums.
func EnumValues(values ...interface{}) *[]interface{} {
	list := make([]interface{}, 0, len(values))
	list = append(list, values...)
	return &list
}

// UpdateSchemaConstraints updates the constraints of one or more existing
// fields of a collection. Unlike CreateCollection (which sends a full Schema),
// it sends only the fields named in constraints, and each SchemaConstraintUpdate
// serializes only the attributes the caller set.
//
// Current servers replace a named field's constraints rather than merging
// them: each update must carry Unique, Required and Enums, and Max, Min and
// Regex are cleared when left unset. Default and FieldType are changed only
// when set. For Enums, nil omits the key, EnumValues() sends an empty list
// (clearing the field's enums) and EnumValues(values...) sets them; see
// SchemaConstraintUpdate.
//
// A FieldType that is set is checked first: a name in any casing of
// ValidFieldTypes is sent in the server's exact spelling, and an unknown name
// returns an error before any request. The caller's constraints and the strings
// they point to are not modified.
//
// It PUTs to /api/schemas/{collection} with body {"constraints": constraints},
// matching the server's schema-constraints-update request contract.
func (c *Client) UpdateSchemaConstraints(collection string, constraints map[string]SchemaConstraintUpdate) error {
	if constraints != nil {
		checked := make(map[string]SchemaConstraintUpdate, len(constraints))
		for name, update := range constraints {
			if update.FieldType != nil {
				normalized, err := NormalizeFieldType(*update.FieldType)
				if err != nil {
					return fmt.Errorf("field %q: %w", name, err)
				}
				update.FieldType = &normalized
			}
			checked[name] = update
		}
		constraints = checked
	}
	endpoint := fmt.Sprintf("/api/schemas/%s", url.PathEscape(collection))
	body := map[string]interface{}{
		"constraints": constraints,
	}
	_, err := c.makeRequest("PUT", endpoint, body)
	return err
}
