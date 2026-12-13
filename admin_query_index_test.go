package ekodb

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestCreateQueryIndexSendsCompositeUniqueRequest(t *testing.T) {
	client := adminTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/indexes/query/orders" {
			t.Errorf("request = %s %s, want POST /api/indexes/query/orders", r.Method, r.URL.Path)
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		want := map[string]interface{}{
			"label":      "orders_customer_sku",
			"fields":     []interface{}{"customer_id", "sku"},
			"index_type": "BTree",
			"unique":     true,
			"sparse":     false,
		}
		if !reflect.DeepEqual(body, want) {
			t.Errorf("body = %v, want %v", body, want)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"status":"success","message":"created","index":{"label":"orders_customer_sku","collection":"orders","fields":["customer_id","sku"],"index_type":"BTree","unique":true,"sparse":false}}`)
	})

	index, err := client.CreateQueryIndex("orders", QueryIndexRequest{
		Label:     "orders_customer_sku",
		Fields:    []string{"customer_id", "sku"},
		IndexType: QueryIndexBTree,
		Unique:    true,
	})
	if err != nil {
		t.Fatalf("CreateQueryIndex failed: %v", err)
	}
	if index.Label != "orders_customer_sku" || index.Collection != "orders" || index.Field != "" {
		t.Errorf("index = %+v, want composite orders_customer_sku with no field", index)
	}
	if !reflect.DeepEqual(index.Fields, []string{"customer_id", "sku"}) || index.IndexType != QueryIndexBTree || !index.Unique || index.Sparse {
		t.Errorf("index = %+v", index)
	}
}

// A refused unique index is a typed 409. The AdminClient redacts server text
// by policy, so the message is not asserted here: whether a conflict names the
// shared values is an open decision (see the query-index changelog entry).
func TestCreateQueryIndexConflictIsTyped409(t *testing.T) {
	client := adminTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":"records already repeat customer_id=7, sku=A-1"}`)
	})

	_, err := client.CreateQueryIndex("orders", QueryIndexRequest{
		Label:     "orders_customer_sku",
		Fields:    []string{"customer_id", "sku"},
		IndexType: QueryIndexHash,
		Unique:    true,
	})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("err = %v (%T), want *HTTPError", err, err)
	}
	if httpErr.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", httpErr.StatusCode)
	}
}

func TestListQueryIndexesDecodesSingleAndCompositeIndexes(t *testing.T) {
	client := adminTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/indexes/query/orders" {
			t.Errorf("request = %s %s, want GET /api/indexes/query/orders", r.Method, r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"collection":"orders","count":2,"indexes":[
			{"label":"orders_sku","collection":"orders","field":"sku","fields":["sku"],"index_type":"Hash","unique":false,"sparse":true},
			{"label":"orders_customer_sku","collection":"orders","fields":["customer_id","sku"],"index_type":"BTree","unique":true,"sparse":false}
		]}`)
	})

	indexes, err := client.ListQueryIndexes("orders")
	if err != nil {
		t.Fatalf("ListQueryIndexes failed: %v", err)
	}
	if len(indexes) != 2 {
		t.Fatalf("got %d indexes, want 2", len(indexes))
	}
	if indexes[0].Field != "sku" || !indexes[0].Sparse || indexes[0].IndexType != QueryIndexHash {
		t.Errorf("single-field index = %+v", indexes[0])
	}
	if indexes[1].Field != "" || !reflect.DeepEqual(indexes[1].Fields, []string{"customer_id", "sku"}) || !indexes[1].Unique {
		t.Errorf("composite index = %+v, want no field and fields [customer_id sku]", indexes[1])
	}
}

func TestListQueryIndexesRejectsResponseWithoutIndexes(t *testing.T) {
	client := adminTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"collection":"orders","count":0}`)
	})

	if _, err := client.ListQueryIndexes("orders"); err == nil {
		t.Fatal("expected an error for a response with no indexes array")
	}
}

func TestDeleteQueryIndexNamesCompositeByJoinedFields(t *testing.T) {
	var paths []string
	client := adminTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("method = %s, want DELETE", r.Method)
		}
		paths = append(paths, r.URL.Path)
		_, _ = io.WriteString(w, `{"status":"success","message":"deleted"}`)
	})

	if err := client.DeleteQueryIndex("orders", []string{"customer_id", "sku"}); err != nil {
		t.Fatalf("composite delete failed: %v", err)
	}
	if err := client.DeleteQueryIndex("orders", []string{"sku"}); err != nil {
		t.Fatalf("single-field delete failed: %v", err)
	}
	want := []string{"/api/indexes/query/orders/customer_id+sku", "/api/indexes/query/orders/sku"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

// Invalid input is refused before any request is sent.
func TestQueryIndexRefusesInvalidInputWithoutRequest(t *testing.T) {
	var requests atomic.Int32
	client := adminTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{}`)
	})

	validFields := []string{"customer_id", "sku"}
	createCases := map[string]struct {
		collection string
		request    QueryIndexRequest
	}{
		"blank label":       {"orders", QueryIndexRequest{Label: "  ", Fields: validFields, IndexType: QueryIndexHash}},
		"no fields":         {"orders", QueryIndexRequest{Label: "x", Fields: nil, IndexType: QueryIndexHash}},
		"empty field name":  {"orders", QueryIndexRequest{Label: "x", Fields: []string{"customer_id", ""}, IndexType: QueryIndexHash}},
		"field with plus":   {"orders", QueryIndexRequest{Label: "x", Fields: []string{"a+b"}, IndexType: QueryIndexHash}},
		"empty collection":  {"", QueryIndexRequest{Label: "x", Fields: validFields, IndexType: QueryIndexHash}},
		"padded label":      {"orders", QueryIndexRequest{Label: " x", Fields: validFields, IndexType: QueryIndexHash}},
		"padded collection": {" orders", QueryIndexRequest{Label: "x", Fields: validFields, IndexType: QueryIndexHash}},
		"padded field":      {"orders", QueryIndexRequest{Label: "x", Fields: []string{" sku"}, IndexType: QueryIndexHash}},
		"trailing field":    {"orders", QueryIndexRequest{Label: "x", Fields: []string{"sku "}, IndexType: QueryIndexHash}},
	}
	for name, tc := range createCases {
		if _, err := client.CreateQueryIndex(tc.collection, tc.request); err == nil {
			t.Errorf("CreateQueryIndex %s: expected a refusal", name)
		}
	}

	deleteCases := map[string][]string{
		"no fields":        nil,
		"empty field name": {"customer_id", ""},
		"field with plus":  {"a+b"},
		"padded field":     {" sku"},
		"trailing field":   {"customer_id", "sku "},
	}
	for name, fields := range deleteCases {
		if err := client.DeleteQueryIndex("orders", fields); err == nil {
			t.Errorf("DeleteQueryIndex %s: expected a refusal", name)
		}
	}
	if err := client.DeleteQueryIndex("", validFields); err == nil {
		t.Error("DeleteQueryIndex with an empty collection: expected a refusal")
	}
	if err := client.DeleteQueryIndex(" orders", validFields); err == nil {
		t.Error("DeleteQueryIndex with a padded collection: expected a refusal")
	}

	if _, err := client.ListQueryIndexes(""); err == nil {
		t.Error("ListQueryIndexes with an empty collection: expected a refusal")
	}
	if _, err := client.ListQueryIndexes("orders "); err == nil {
		t.Error("ListQueryIndexes with a trailing-space collection: expected a refusal")
	}

	if n := requests.Load(); n != 0 {
		t.Fatalf("%d request(s) sent for invalid input, want none", n)
	}
}

// "." and ".." survive URL path escaping, so as a collection or field they would
// name a different route on the wire. They are refused before any request.
func TestQueryIndexRefusesDotPathSegmentsWithoutRequest(t *testing.T) {
	var requests atomic.Int32
	client := adminTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{}`)
	})

	for _, collection := range []string{".", ".."} {
		if _, err := client.CreateQueryIndex(collection, QueryIndexRequest{Label: "x", Fields: []string{"sku"}, IndexType: QueryIndexHash}); err == nil {
			t.Errorf("CreateQueryIndex collection %q: expected a refusal", collection)
		}
		if _, err := client.ListQueryIndexes(collection); err == nil {
			t.Errorf("ListQueryIndexes collection %q: expected a refusal", collection)
		}
		if err := client.DeleteQueryIndex(collection, []string{"sku"}); err == nil {
			t.Errorf("DeleteQueryIndex collection %q: expected a refusal", collection)
		}
	}
	for _, field := range []string{".", ".."} {
		if _, err := client.CreateQueryIndex("orders", QueryIndexRequest{Label: "x", Fields: []string{field}, IndexType: QueryIndexHash}); err == nil {
			t.Errorf("CreateQueryIndex field %q: expected a refusal", field)
		}
		if err := client.DeleteQueryIndex("orders", []string{field}); err == nil {
			t.Errorf("DeleteQueryIndex field %q: expected a refusal", field)
		}
	}
	if err := client.DeleteQueryIndex("orders", []string{"customer_id", ".."}); err == nil {
		t.Error("DeleteQueryIndex with a dot-dot field in a composite: expected a refusal")
	}

	if n := requests.Load(); n != 0 {
		t.Fatalf("%d request(s) sent for dot path segments, want none", n)
	}
}
