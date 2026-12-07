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

// TestTicketFormatIsOneCommandAway: an agent about to write a ticket finds every key without reading existing
// tickets. `ticket schema` prints the schema; a ticket command's --help prints that command's usage, and the ones
// that write tickets name the schema; so do the planner's card and the error for a file that does not parse.
func TestTicketFormatIsOneCommandAway(t *testing.T) {
	d := newRepo(t, "")
	out, c := sw(t, d, "", "ticket", "schema")
	var s map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &s); c != 0 || err != nil {
		t.Fatalf("ticket schema (exit %d) is not the JSON schema: %v\n%.300s", c, err, out)
	}
	must(t, `"max_context"`, out, c)

	out, c = sw(t, d, "", "ticket", "new", "--help")
	for _, want := range []string{"usage: swairm ticket new --title T", "--accept", "--max-context", "swairm ticket schema"} {
		must(t, want, out, c)
	}
	if out, _ = sw(t, d, "", "ticket", "list", "--all"); strings.Contains(out, "t-1") {
		t.Fatalf("ticket new --help made a ticket:\n%s", out)
	}
	out, c = sw(t, d, "", "ticket", "import", "--help")
	must(t, "usage: swairm ticket import", out, c)
	must(t, "swairm ticket schema", out, c)
	out, c = sw(t, d, "", "ticket", "set", "--help")
	must(t, "max_context", out, c)
	out, c = sw(t, d, "", "ticket", "--help")
	must(t, "schema", out, c)

	out, c = sw(t, d, "", "role", "planner")
	must(t, "swairm ticket schema", out, c)

	bad := d + "/bad.json"
	write(t, bad, `[{"title": "x", "priority": "high"}]`)
	if out, c = sw(t, d, "", "ticket", "import", bad); c == 0 || !strings.Contains(out, "swairm ticket schema") {
		t.Fatalf("a file that does not parse (exit %d) does not name the schema:\n%s", c, out)
	}
}
