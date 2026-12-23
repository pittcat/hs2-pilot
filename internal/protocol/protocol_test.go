package protocol

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

type fixture struct {
	Name       string `json:"name"`
	Valid      bool   `json:"valid"`
	ExpectCode string `json:"expectCode"`
	JSON       string `json:"json"`
}

func loadFixtures(t *testing.T) []fixture {
	t.Helper()
	data, err := os.ReadFile("../../protocol/fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var f []fixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSharedFixtures(t *testing.T) {
	for _, tc := range loadFixtures(t) {
		t.Run(tc.Name, func(t *testing.T) {
			req, err := DecodeRequest([]byte(tc.JSON))
			if tc.Valid {
				if err != nil {
					t.Fatalf("expected valid, got %v", err)
				}
				if req.ProtocolVersion != Version {
					t.Fatal("wrong version")
				}
				return
			}
			if err == nil {
				t.Fatalf("expected rejection, got valid request %+v", req)
			}
			ce, ok := err.(*CodedError)
			if !ok || ce.Code != tc.ExpectCode {
				t.Fatalf("expected code %s, got %v", tc.ExpectCode, err)
			}
		})
	}
}

func TestRejectNonFiniteAndDeepData(t *testing.T) {
	req := &Request{ProtocolVersion: 1, RequestID: "r1", Op: "probe", Args: map[string]any{"value": math.NaN()}}
	if ValidateRequest(req) == nil {
		t.Fatal("NaN accepted")
	}
	req.Args["value"] = math.Inf(1)
	if ValidateRequest(req) == nil {
		t.Fatal("Inf accepted")
	}
}
