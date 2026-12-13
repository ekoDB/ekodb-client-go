package ekodb

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// QueryIndexType is the storage structure of a query index.
type QueryIndexType string

const (
	// QueryIndexHash serves equality lookups.
	QueryIndexHash QueryIndexType = "Hash"
	// QueryIndexBTree serves equality and range lookups.
	QueryIndexBTree QueryIndexType = "BTree"
)

// QueryIndexRequest describes a query index to create.
type QueryIndexRequest struct {
	// Label names the index. It is required and is reported back by ListQueryIndexes.
	Label string `json:"label"`
	// Fields are indexed in order. More than one field makes a composite index.
	Fields []string `json:"fields"`
	// IndexType selects Hash or BTree storage.
	IndexType QueryIndexType `json:"index_type"`
	// Unique refuses a write that repeats an indexed value combination.
	Unique bool `json:"unique"`
	// Sparse leaves out records that lack an indexed field.
	Sparse bool `json:"sparse"`
}

// QueryIndex is a query index as the server reports it.
type QueryIndex struct {
	Label      string `json:"label"`
	Collection string `json:"collection"`
	// Field is set for a single-field index and empty for a composite one.
	Field     string         `json:"field,omitempty"`
	Fields    []string       `json:"fields"`
	IndexType QueryIndexType `json:"index_type"`
	Unique    bool           `json:"unique"`
	Sparse    bool           `json:"sparse"`
}

// isDotPathSegment reports whether s is "." or "..". URL path escaping leaves
// both unchanged, so as a route segment they would name another route.
func isDotPathSegment(s string) bool {
	return s == "." || s == ".."
}

// isPaddedName reports whether s has leading or trailing whitespace. Such a name
// is refused rather than trimmed: trimming would silently index a different name
// than the caller wrote.
func isPaddedName(s string) bool {
	return strings.TrimSpace(s) != s
}

// validateQueryIndexCollection refuses a collection that cannot name a route.
func validateQueryIndexCollection(collection string) error {
	if strings.TrimSpace(collection) == "" {
		return fmt.Errorf("a query index needs a collection")
	}
	if isPaddedName(collection) {
		return fmt.Errorf("a query index collection cannot have leading or trailing whitespace: %q", collection)
	}
	if isDotPathSegment(collection) {
		return fmt.Errorf("a query index collection cannot be %q", collection)
	}
	return nil
}

// validateQueryIndexFields refuses a field list the server would index wrongly:
// none at all, an empty name, padded whitespace, a dot path segment, or a name
// containing "+", the separator a composite index is named by on delete.
func validateQueryIndexFields(fields []string) error {
	if len(fields) == 0 {
		return fmt.Errorf("a query index needs at least one field")
	}
	for _, field := range fields {
		if strings.TrimSpace(field) == "" {
			return fmt.Errorf("a query index field name cannot be empty")
		}
		if isPaddedName(field) {
			return fmt.Errorf("query index field name %q cannot have leading or trailing whitespace", field)
		}
		if isDotPathSegment(field) {
			return fmt.Errorf("a query index field name cannot be %q", field)
		}
		if strings.Contains(field, "+") {
			return fmt.Errorf("query index field name %q cannot contain '+'", field)
		}
	}
	return nil
}

// CreateQueryIndex creates a query index on a collection. A unique index over
// records that already repeat a value combination is refused with an HTTPError
// whose status is 409; the AdminClient redacts the server's message.
func (a *AdminClient) CreateQueryIndex(collection string, request QueryIndexRequest) (*QueryIndex, error) {
	if err := validateQueryIndexCollection(collection); err != nil {
		return nil, err
	}
	if strings.TrimSpace(request.Label) == "" {
		return nil, fmt.Errorf("a query index needs a label")
	}
	if isPaddedName(request.Label) {
		return nil, fmt.Errorf("a query index label cannot have leading or trailing whitespace: %q", request.Label)
	}
	if err := validateQueryIndexFields(request.Fields); err != nil {
		return nil, err
	}
	data, err := a.client.makeRequest(http.MethodPost, "/api/indexes/query/"+url.PathEscape(collection), request)
	if err != nil {
		return nil, err
	}
	var response struct {
		Index *QueryIndex `json:"index"`
	}
	if err := json.Unmarshal(data, &response); err != nil || response.Index == nil {
		return nil, invalidAdminResponse()
	}
	return response.Index, nil
}

// ListQueryIndexes returns the query indexes on a collection.
func (a *AdminClient) ListQueryIndexes(collection string) ([]QueryIndex, error) {
	if err := validateQueryIndexCollection(collection); err != nil {
		return nil, err
	}
	data, err := a.client.makeRequest(http.MethodGet, "/api/indexes/query/"+url.PathEscape(collection), nil)
	if err != nil {
		return nil, err
	}
	var response struct {
		Indexes []QueryIndex `json:"indexes"`
	}
	if err := json.Unmarshal(data, &response); err != nil || response.Indexes == nil {
		return nil, invalidAdminResponse()
	}
	return response.Indexes, nil
}

// DeleteQueryIndex removes the index on the given fields. A composite index is
// named by its fields in the order it was created, for example
// DeleteQueryIndex("orders", []string{"customer_id", "sku"}).
func (a *AdminClient) DeleteQueryIndex(collection string, fields []string) error {
	if err := validateQueryIndexCollection(collection); err != nil {
		return err
	}
	if err := validateQueryIndexFields(fields); err != nil {
		return err
	}
	key := strings.Join(fields, "+")
	_, err := a.client.makeRequest(http.MethodDelete, "/api/indexes/query/"+url.PathEscape(collection)+"/"+url.PathEscape(key), nil)
	return err
}
