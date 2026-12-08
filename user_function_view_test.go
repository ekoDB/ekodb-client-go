package ekodb

// Read-only discovery views omit `functions`; full definitions include it.
// Drives the public Client methods over httptest against the shared contract
// fixture (test-fixtures/user-function-view-contract.json, identical to
// ekoDB/ekodb-client@19f2d31:test-fixtures/user-function-view-contract.json).

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

type userFunctionViewFixture struct {
	DiscoveryView  json.RawMessage `json:"discovery_view"`
	FullDefinition json.RawMessage `json:"full_definition"`
	EmptyStageList json.RawMessage `json:"empty_stage_list"`
}

func loadUserFunctionViewFixture(t *testing.T) userFunctionViewFixture {
	t.Helper()
	data, err := os.ReadFile("test-fixtures/user-function-view-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture userFunctionViewFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestGetUserFunction_discoveryViewLeavesStagesOmitted(t *testing.T) {
	fixture := loadUserFunctionViewFixture(t)
	read, err := functionClientAgainst(t, 200, fixture.DiscoveryView, nil).GetUserFunction("orders_lookup")
	if err != nil {
		t.Fatal(err)
	}
	if read.Label != "orders_lookup" || read.HTTPPath == nil || *read.HTTPPath != "/orders/:id" {
		t.Fatalf("discovery metadata not read: %+v", read)
	}
	if read.Functions != nil {
		t.Fatalf("omitted stage list must stay nil, got %v", read.Functions)
	}
}

func TestListFunctions_acceptsDiscoveryViewWithoutStages(t *testing.T) {
	fixture := loadUserFunctionViewFixture(t)
	body := append(append([]byte("["), fixture.DiscoveryView...), []byte("]")...)
	listed, err := functionClientAgainst(t, 200, body, nil).ListFunctions(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Functions != nil {
		t.Fatalf("list of discovery views mis-read: %+v", listed)
	}
}

func TestGetUserFunction_fullDefinitionKeepsStages(t *testing.T) {
	fixture := loadUserFunctionViewFixture(t)
	read, err := functionClientAgainst(t, 200, fixture.FullDefinition, nil).GetUserFunction("orders_lookup")
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Functions) != 1 {
		t.Fatalf("full definition stages = %d, want 1", len(read.Functions))
	}
}

func TestGetUserFunction_emptyStageListIsPresentAndEmpty(t *testing.T) {
	fixture := loadUserFunctionViewFixture(t)
	read, err := functionClientAgainst(t, 200, fixture.EmptyStageList, nil).GetUserFunction("orders_noop")
	if err != nil {
		t.Fatal(err)
	}
	if read.Functions == nil || len(read.Functions) != 0 {
		t.Fatalf("explicit empty stage list must be non-nil and empty, got %v", read.Functions)
	}
}

// unsentWriteClient answers the token exchange the constructor makes, then counts
// every other request. A write refused before it is sent leaves the count at zero.
func unsentWriteClient(t *testing.T) (*Client, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	token := mockTokenHandler(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/token" {
			token(w, r)
			return
		}
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	return createTestClient(t, server), &hits
}

func TestWritesWithoutStageListAreRefusedBeforeSending(t *testing.T) {
	definition := UserFunction{Label: "orders_lookup", Name: "Orders lookup"}
	writes := map[string]func(*Client) error{
		"SaveFunction": func(c *Client) error {
			_, err := c.SaveFunction(definition)
			return err
		},
		"UpdateFunction": func(c *Client) error {
			return c.UpdateFunction("view-id", definition)
		},
		"SaveUserFunction": func(c *Client) error {
			_, err := c.SaveUserFunction(definition)
			return err
		},
		"UpdateUserFunction": func(c *Client) error {
			return c.UpdateUserFunction("orders_lookup", definition)
		},
	}
	for name, write := range writes {
		client, hits := unsentWriteClient(t)
		err := write(client)
		if err == nil || !strings.Contains(err.Error(), "no stage list") {
			t.Fatalf("%s: want a no-stage-list refusal, got %v", name, err)
		}
		if n := hits.Load(); n != 0 {
			t.Fatalf("%s: refused write reached the server %d time(s)", name, n)
		}
	}
}

func TestSaveUserFunction_emptyStageListIsSentAsEmptyArray(t *testing.T) {
	var recorded recordedRequest
	definition := UserFunction{Label: "orders_noop", Name: "No-op", Functions: []FunctionStageConfig{}}
	if _, err := functionClientAgainst(t, 200, []byte(`{"status":"success","id":"noop-id"}`), &recorded).SaveUserFunction(definition); err != nil {
		t.Fatal(err)
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal([]byte(recorded.Body), &sent); err != nil {
		t.Fatal(err)
	}
	if string(sent["functions"]) != "[]" {
		t.Fatalf("empty stage list must be sent as [], got %s", sent["functions"])
	}
}

func TestUpdateUserFunction_emptyStageListIsSentAsEmptyArray(t *testing.T) {
	var recorded recordedRequest
	definition := UserFunction{Label: "orders_noop", Name: "No-op", Functions: []FunctionStageConfig{}}
	if err := functionClientAgainst(t, 200, []byte(`{"status":"success"}`), &recorded).UpdateUserFunction("orders_noop", definition); err != nil {
		t.Fatal(err)
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal([]byte(recorded.Body), &sent); err != nil {
		t.Fatal(err)
	}
	if string(sent["functions"]) != "[]" {
		t.Fatalf("empty stage list must be sent as [], got %s", sent["functions"])
	}
}

// TestMarshalUserFunction_stageListStates pins the wire form of the two states a
// caller can set: a nil stage list is omitted, an empty one is sent as [].
func TestMarshalUserFunction_stageListStates(t *testing.T) {
	cases := map[string]struct {
		functions []FunctionStageConfig
		want      string
	}{
		"nil is omitted": {functions: nil, want: ""},
		"empty is []":    {functions: []FunctionStageConfig{}, want: "[]"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(UserFunction{Label: "orders_lookup", Name: "Orders lookup", Functions: tc.functions})
			if err != nil {
				t.Fatal(err)
			}
			var sent map[string]json.RawMessage
			if err := json.Unmarshal(raw, &sent); err != nil {
				t.Fatal(err)
			}
			got, present := sent["functions"]
			if tc.want == "" {
				if present {
					t.Fatalf("nil stage list must be omitted, got %s", got)
				}
				return
			}
			if !present || string(got) != tc.want {
				t.Fatalf("functions = %s (present=%v), want %s", got, present, tc.want)
			}
		})
	}
}
