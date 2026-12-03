package app

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestTicketsSchemaCoversTicket: the schema parses, and it names every key of a ticket's definition, so a field
// added to Ticket is added to the schema too.
func TestTicketsSchemaCoversTicket(t *testing.T) {
	var s struct {
		Defs map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(ticketsSchema, &s); err != nil {
		t.Fatalf("tickets.schema.json: %v", err)
	}
	props := s.Defs["ticket"].Properties
	rt := reflect.TypeOf(Ticket{})
	for i := 0; i < rt.NumField(); i++ {
		k, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		if k == "" || k == "-" {
			continue
		}
		if _, ok := props[k]; !ok {
			t.Errorf("tickets.schema.json has no %q, a key of Ticket", k)
		}
	}
	for _, k := range []string{"state", "hold_reason", "watch"} {
		if _, ok := props[k]; !ok {
			t.Errorf("tickets.schema.json has no %q", k)
		}
	}
}
