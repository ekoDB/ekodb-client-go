package ekodb

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestFieldTypeCaseNormalisation(t *testing.T) {
	if len(ValidFieldTypes) != 16 {
		t.Fatalf("ValidFieldTypes has %d names, want 16", len(ValidFieldTypes))
	}
	for _, exact := range ValidFieldTypes {
		for _, input := range []string{exact, strings.ToLower(exact), strings.ToUpper(exact)} {
			t.Run(exact+"/"+input, func(t *testing.T) {
				if got := NewFieldTypeSchemaBuilder(input).Build().FieldType; got != exact {
					t.Errorf("NewFieldTypeSchemaBuilder(%q) FieldType = %q, want %q", input, got, exact)
				}
				checked, err := NewFieldTypeSchemaBuilderChecked(input)
				if err != nil {
					t.Fatalf("NewFieldTypeSchemaBuilderChecked(%q) error: %v", input, err)
				}
				if got := checked.Build().FieldType; got != exact {
					t.Errorf("NewFieldTypeSchemaBuilderChecked(%q) FieldType = %q, want %q", input, got, exact)
				}
				if got, err := NormalizeFieldType(input); err != nil || got != exact {
					t.Errorf("NormalizeFieldType(%q) = %q, %v; want %q", input, got, err, exact)
				}
			})
		}
	}
}

func TestFieldTypeUnknownNameRejectedBeforeRequest(t *testing.T) {
	for _, bad := range []string{"Strings", "", "text", " String", "int"} {
		t.Run("name="+bad, func(t *testing.T) {
			if _, err := NewFieldTypeSchemaBuilderChecked(bad); err == nil {
				t.Errorf("NewFieldTypeSchemaBuilderChecked(%q) returned no error", bad)
			}
			if _, err := NormalizeFieldType(bad); err == nil {
				t.Errorf("NormalizeFieldType(%q) returned no error", bad)
			}

			requests := 0
			server := createTestServer(t, map[string]http.HandlerFunc{
				"POST /api/collections/things": func(w http.ResponseWriter, r *http.Request) {
					requests++
					w.WriteHeader(http.StatusOK)
				},
			})
			defer server.Close()
			client := createTestClient(t, server)
			schema := NewSchemaBuilder().
				AddField("ok", NewFieldTypeSchemaBuilder("string").Build()).
				AddField("bad", NewFieldTypeSchemaBuilder(bad).Build()).
				Build()
			err := client.CreateCollection("things", schema)
			if err == nil || !strings.Contains(err.Error(), "invalid field type") {
				t.Fatalf("CreateCollection error = %v, want invalid field type", err)
			}
			if requests != 0 {
				t.Errorf("CreateCollection sent %d request(s) for an unknown field type", requests)
			}
		})
	}
}

func TestCreateCollectionNormalisesStructLiteralFieldType(t *testing.T) {
	var sent map[string]map[string]map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"POST /api/collections/things": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&sent)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		},
	})
	defer server.Close()
	client := createTestClient(t, server)
	schema := Schema{Fields: map[string]FieldTypeSchema{"id": {FieldType: "uuid"}}}
	if err := client.CreateCollection("things", schema); err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
	if got := sent["fields"]["id"]["field_type"]; got != "UUID" {
		t.Errorf("wire field_type = %v, want UUID", got)
	}
	if schema.Fields["id"].FieldType != "uuid" {
		t.Errorf("caller's schema was mutated: %q", schema.Fields["id"].FieldType)
	}
}

func TestVectorIndexEfSearchWire(t *testing.T) {
	encode := func(schema FieldTypeSchema) map[string]interface{} {
		t.Helper()
		body, err := json.Marshal(schema)
		if err != nil {
			t.Fatalf("marshal schema: %v", err)
		}
		var decoded map[string]interface{}
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatalf("decode schema: %v", err)
		}
		return decoded["index"].(map[string]interface{})
	}

	with := encode(NewFieldTypeSchemaBuilder("Vector").VectorIndex(VectorIndexHNSW, DistanceMetricCosine, 16, 200, 64).Build())
	without := encode(NewFieldTypeSchemaBuilder("Vector").VectorIndex(VectorIndexHNSW, DistanceMetricCosine, 16, 200).Build())
	if with["ef_search"] != float64(64) {
		t.Fatalf("index ef_search = %v, want 64", with["ef_search"])
	}
	if _, present := without["ef_search"]; present {
		t.Fatalf("unset ef_search was sent: %v", without)
	}
}

func TestVectorIndexDimensionWire(t *testing.T) {
	encode := func(schema FieldTypeSchema) map[string]interface{} {
		t.Helper()
		body, err := json.Marshal(schema)
		if err != nil {
			t.Fatalf("marshal schema: %v", err)
		}
		var decoded map[string]interface{}
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatalf("decode schema: %v", err)
		}
		return decoded["index"].(map[string]interface{})
	}

	with := encode(NewFieldTypeSchemaBuilder("Vector").VectorIndex(VectorIndexHNSW, DistanceMetricCosine, 16, 200).Dimension(384).Build())
	without := encode(NewFieldTypeSchemaBuilder("Vector").VectorIndex(VectorIndexHNSW, DistanceMetricCosine, 16, 200).Build())
	if with["dimension"] != float64(384) {
		t.Fatalf("index dimension = %v, want 384", with["dimension"])
	}
	if _, present := without["dimension"]; present {
		t.Fatalf("unset dimension was sent: %v", without)
	}

	// Dimension on a field with no vector index must not invent one.
	plain := NewFieldTypeSchemaBuilder("String").Dimension(384).Build()
	if plain.Index != nil {
		t.Fatalf("Dimension created an index on a non-vector field: %+v", plain.Index)
	}

	// Dimension on a non-vector index must not leak into it.
	text := NewFieldTypeSchemaBuilder("String").TextIndex("english").Dimension(384).Build()
	if text.Index == nil || text.Index.Dimension != nil {
		t.Fatalf("Dimension leaked into a text index: %+v", text.Index)
	}
}

// TestUpdateSchemaConstraintsRequestShape proves UpdateSchemaConstraints PUTs
// to /api/schemas/{collection} with a top-level "constraints" key — matching
// the server's schema-constraints-update request contract exactly.
// docs.ekodb.io previously documented a client.UpdateSchema method
// using a "fields" envelope that never existed in this client; this test pins
// the real wire shape so that mistake cannot recur.
func TestUpdateSchemaConstraintsRequestShape(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)

	fieldType := "string"
	required := true
	unique := false
	minVal := 1.0
	maxVal := 100.0
	regex := "^[a-z]+$"

	constraints := map[string]SchemaConstraintUpdate{
		"email": {
			FieldType: &fieldType,
			Required:  &required,
			Unique:    &unique,
			Regex:     &regex,
		},
		"age": {
			Min: &minVal,
			Max: &maxVal,
			// Enums intentionally left nil to prove it is omitted.
		},
	}

	if err := client.UpdateSchemaConstraints("users", constraints); err != nil {
		t.Fatalf("UpdateSchemaConstraints failed: %v", err)
	}

	if got.method != "PUT" {
		t.Errorf("method = %q, want PUT", got.method)
	}
	wantPath := "/api/schemas/users"
	if got.escapedPath != wantPath {
		t.Errorf("escaped path = %q, want %q", got.escapedPath, wantPath)
	}

	var body map[string]interface{}
	if err := json.Unmarshal(got.body, &body); err != nil {
		t.Fatalf("request body is not JSON: %v (body=%s)", err, got.body)
	}

	// The top-level key MUST be "constraints" — never "fields" (the wrong
	// envelope docs.ekodb.io previously documented for a method that never
	// existed in this client).
	if _, present := body["fields"]; present {
		t.Error(`request body carries a top-level "fields" key — the server expects "constraints"`)
	}
	rawConstraints, present := body["constraints"]
	if !present {
		t.Fatalf(`request body missing top-level "constraints" key; body=%s`, got.body)
	}
	if len(body) != 1 {
		t.Errorf("request body has %d top-level keys, want exactly 1 (\"constraints\"); body=%s", len(body), got.body)
	}

	constraintsMap, ok := rawConstraints.(map[string]interface{})
	if !ok {
		t.Fatalf("constraints is not a JSON object: %T (%v)", rawConstraints, rawConstraints)
	}

	emailRaw, ok := constraintsMap["email"].(map[string]interface{})
	if !ok {
		t.Fatalf("constraints.email is not a JSON object: %v", constraintsMap["email"])
	}
	// The caller passed "string"; the server only accepts the exact-case name.
	if emailRaw["field_type"] != "String" {
		t.Errorf("constraints.email.field_type = %v, want %q", emailRaw["field_type"], "String")
	}
	if fieldType != "string" {
		t.Errorf("the caller's field type was modified to %q; it must stay %q", fieldType, "string")
	}
	if emailRaw["required"] != true {
		t.Errorf("constraints.email.required = %v, want true", emailRaw["required"])
	}
	if emailRaw["unique"] != false {
		t.Errorf("constraints.email.unique = %v, want false", emailRaw["unique"])
	}
	if emailRaw["regex"] != regex {
		t.Errorf("constraints.email.regex = %v, want %q", emailRaw["regex"], regex)
	}
	// default/enums/max/min were never set on "email" — omitempty must drop
	// them from the wire body entirely (partial-update semantics).
	for _, key := range []string{"default", "enums", "max", "min"} {
		if _, present := emailRaw[key]; present {
			t.Errorf("constraints.email carries unset key %q on the wire; omitempty should have dropped it", key)
		}
	}

	ageRaw, ok := constraintsMap["age"].(map[string]interface{})
	if !ok {
		t.Fatalf("constraints.age is not a JSON object: %v", constraintsMap["age"])
	}
	if ageRaw["min"] != minVal {
		t.Errorf("constraints.age.min = %v, want %v", ageRaw["min"], minVal)
	}
	if ageRaw["max"] != maxVal {
		t.Errorf("constraints.age.max = %v, want %v", ageRaw["max"], maxVal)
	}
	for _, key := range []string{"field_type", "default", "unique", "required", "enums", "regex"} {
		if _, present := ageRaw[key]; present {
			t.Errorf("constraints.age carries unset key %q on the wire; omitempty should have dropped it", key)
		}
	}
}

// TestUpdateSchemaConstraintsEnumsStates proves the three Enums states stay
// distinct on the wire: nil omits the key, an empty list sends "enums":[]
// (clearing the field's enums), and values are sent as given.
func TestUpdateSchemaConstraintsEnumsStates(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()
	client := createTestClient(t, server)

	constraints := map[string]SchemaConstraintUpdate{
		"cleared":   {Enums: EnumValues()},
		"untouched": {Enums: nil},
		"set":       {Enums: EnumValues("draft", "published")},
		"literal":   {Enums: &[]interface{}{}},
	}
	if err := client.UpdateSchemaConstraints("posts", constraints); err != nil {
		t.Fatalf("UpdateSchemaConstraints failed: %v", err)
	}

	var body struct {
		Constraints map[string]map[string]json.RawMessage `json:"constraints"`
	}
	if err := json.Unmarshal(got.body, &body); err != nil {
		t.Fatalf("request body is not JSON: %v (body=%s)", err, got.body)
	}
	for _, field := range []string{"cleared", "literal"} {
		raw, present := body.Constraints[field]["enums"]
		if !present {
			t.Errorf("constraints.%s has no enums key; an empty list must be sent; body=%s", field, got.body)
		} else if string(raw) != "[]" {
			t.Errorf("constraints.%s.enums = %s, want []", field, raw)
		}
	}
	if _, present := body.Constraints["untouched"]["enums"]; present {
		t.Errorf("constraints.untouched carries enums; nil must omit it; body=%s", got.body)
	}
	if raw := string(body.Constraints["set"]["enums"]); raw != `["draft","published"]` {
		t.Errorf("constraints.set.enums = %s, want [\"draft\",\"published\"]", raw)
	}
}

func TestEnumValuesWithoutArgumentsIsEmptyNotNil(t *testing.T) {
	values := EnumValues()
	if values == nil {
		t.Fatal("EnumValues() = nil, want a pointer to an empty slice")
	}
	if *values == nil || len(*values) != 0 {
		t.Errorf("*EnumValues() = %#v, want an empty non-nil slice", *values)
	}
}

// TestUpdateSchemaConstraintsCollectionEscaped proves the collection segment
// of PUT /api/schemas/{collection} is url.PathEscape'd, following the same
// convention as every other collection-scoped path in this client.
func TestUpdateSchemaConstraintsCollectionEscaped(t *testing.T) {
	var got capturedRequest
	server := newCapturingServer(t, &got)
	defer server.Close()

	client := createTestClient(t, server)

	const reserved = "a/b c"
	if err := client.UpdateSchemaConstraints(reserved, map[string]SchemaConstraintUpdate{}); err != nil {
		t.Fatalf("UpdateSchemaConstraints failed: %v", err)
	}

	wantPath := "/api/schemas/a%2Fb%20c"
	if got.escapedPath != wantPath {
		t.Errorf("escaped path = %q, want %q", got.escapedPath, wantPath)
	}
}

// UpdateSchemaConstraints sends a field_type too, and the server compares it in
// exact case, so it must normalise and reject the same way CreateCollection does.
func TestUpdateSchemaConstraintsNormalisesEveryFieldType(t *testing.T) {
	for _, valid := range ValidFieldTypes {
		for _, input := range []string{valid, strings.ToLower(valid), strings.ToUpper(valid)} {
			t.Run(input, func(t *testing.T) {
				var sent map[string]map[string]map[string]interface{}
				server := createTestServer(t, map[string]http.HandlerFunc{
					"PUT /api/schemas/things": func(w http.ResponseWriter, r *http.Request) {
						_ = json.NewDecoder(r.Body).Decode(&sent)
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(`{}`))
					},
				})
				defer server.Close()
				client := createTestClient(t, server)
				fieldType := input
				err := client.UpdateSchemaConstraints("things", map[string]SchemaConstraintUpdate{
					"f": {FieldType: &fieldType},
				})
				if err != nil {
					t.Fatalf("UpdateSchemaConstraints(%q): %v", input, err)
				}
				if got := sent["constraints"]["f"]["field_type"]; got != valid {
					t.Errorf("wire field_type = %v, want %q", got, valid)
				}
				if fieldType != input {
					t.Errorf("the caller's field type was modified to %q, want %q", fieldType, input)
				}
			})
		}
	}
}

func TestUpdateSchemaConstraintsRejectsUnknownFieldTypeBeforeRequest(t *testing.T) {
	for _, bad := range []string{"Strings", "", "text", " String", "int"} {
		t.Run("name="+bad, func(t *testing.T) {
			requests := 0
			server := createTestServer(t, map[string]http.HandlerFunc{
				"PUT /api/schemas/things": func(w http.ResponseWriter, r *http.Request) {
					requests++
					w.WriteHeader(http.StatusOK)
				},
			})
			defer server.Close()
			client := createTestClient(t, server)
			fieldType := bad
			err := client.UpdateSchemaConstraints("things", map[string]SchemaConstraintUpdate{
				"bad": {FieldType: &fieldType},
			})
			if err == nil || !strings.Contains(err.Error(), "invalid field type") || !strings.Contains(err.Error(), `"bad"`) {
				t.Fatalf("UpdateSchemaConstraints error = %v, want an invalid field type error naming the field", err)
			}
			if requests != 0 {
				t.Errorf("UpdateSchemaConstraints sent %d request(s) for an unknown field type", requests)
			}
		})
	}
}

func TestUpdateSchemaConstraintsWithoutFieldTypeIsSentUnchanged(t *testing.T) {
	var sent map[string]map[string]map[string]interface{}
	server := createTestServer(t, map[string]http.HandlerFunc{
		"PUT /api/schemas/things": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&sent)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		},
	})
	defer server.Close()
	client := createTestClient(t, server)
	required := true
	if err := client.UpdateSchemaConstraints("things", map[string]SchemaConstraintUpdate{
		"f": {Required: &required},
	}); err != nil {
		t.Fatalf("UpdateSchemaConstraints: %v", err)
	}
	if _, present := sent["constraints"]["f"]["field_type"]; present {
		t.Errorf("field_type was sent although the caller did not set it: %v", sent["constraints"]["f"])
	}
}
