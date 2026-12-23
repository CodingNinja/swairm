package app

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ticket search: which tickets are about these words? An agent runs it before it writes a ticket, so the same work
// is not planned twice, and to see what exists on a subject before it plans. It reads every state: work that has
// landed, or was cancelled, is as much a double as work that waits.
//
// Tickets are ranked, not filtered. An agent words a ticket its own way, so a ticket holding only some of the words
// still counts. A word is worth more the fewer tickets hold it, most when none does, and counts for more in the
// title than in the brief or the log. A ticket is listed when the words it holds are worth at least half of what
// the best ticket holds and a quarter of the whole query: a word most tickets hold ("add", "ticket") brings none
// in by itself, and a query whose telling word is in no ticket finds nothing, not every ticket with the others.

// searchField is one part of a ticket the search reads: the name it is shown by, how much a word found there
// counts, and its text.
type searchField struct {
	name   string
	weight float64
	text   string
}

// searchFields are a ticket's parts, the heaviest first: a word is credited to the first part that holds it.
func searchFields(t *Ticket) []searchField {
	const title, definition, history = 3, 2, 1
	fs := []searchField{{"title", title, t.ID + " " + t.Title}, {"brief", definition, t.Brief}}
	for _, c := range t.Accept {
		line := c.Text
		if c.Run != "" {
			line += " :: " + c.Run
		}
		fs = append(fs, searchField{"accept", definition, line})
	}
	fs = append(fs,
		searchField{"scope", definition, strings.Join(t.Scope, " ")},
		searchField{"read", definition, strings.Join(t.Read, " ")},
		searchField{"epic", definition, t.Epic},
		searchField{"labels", definition, strings.Join(t.Labels, " ")},
		searchField{"type", definition, t.Type},
		searchField{"milestone", definition, t.Milestone})
	for _, k := range ownNames(t.Extra) {
		v := string(t.Extra[k])
		if s := ""; json.Unmarshal(t.Extra[k], &s) == nil {
			v = s
		}
		fs = append(fs, searchField{k, definition, v})
	}
	fs = append(fs, searchField{"hold", history, t.HoldReason}, searchField{"bounce", history, t.Bounce})
	for _, n := range t.Log {
		fs = append(fs, searchField{"log", history, n.Text})
	}
	return fs
}

// searchTerm is one word of a text, in lower case, with its stem and where it starts.
type searchTerm struct {
	w, stem string
	at      int
}

// searchTerms are the words of s: runs of letters and digits, so a path or an identifier gives its parts.
func searchTerms(s string) []searchTerm {
	var out []searchTerm
	start := -1
	add := func(end int) {
		if start >= 0 {
			w := strings.ToLower(s[start:end])
			out = append(out, searchTerm{w, stem(w), start})
			start = -1
		}
	}
	for i, c := range s {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			if start < 0 {
				start = i
			}
			continue
		}
		add(i)
	}
	add(len(s))
	return out
}

// stem cuts a word's ending so that its forms compare equal: ticket and tickets; land, landed and landing; parse,
// parser and parsing; retry and retries. Plain rules for English endings and no dictionary: every word goes through
// the same cuts, so the forms meet even where the stem is not a word, and a miss costs one match.
func stem(w string) string {
	cut := func(end string) {
		if strings.HasSuffix(w, end) && len(w)-len(end) >= 3 {
			w = w[:len(w)-len(end)]
			if n := len(w); n > 3 && w[n-1] == w[n-2] && !strings.ContainsRune("lsz", rune(w[n-1])) {
				w = w[:n-1] // stopped, running, bigger
			}
		}
	}
	if !strings.HasSuffix(w, "ss") {
		cut("s")
	}
	for _, end := range []string{"ing", "ed", "er", "e"} {
		cut(end)
	}
	if len(w) > 3 && strings.HasSuffix(w, "y") {
		w = w[:len(w)-1] + "i"
	}
	return w
}

// finds: a word asked for finds the same word in another form, and, from four letters on, a word it begins (config
// finds configuration). Never the other way round: "timeout" asked for is not every "time". Shorter words find only
// their own forms: "use" is not "user", nor "ui" every word that starts with it.
func (q searchTerm) finds(w searchTerm) bool {
	return q.stem == w.stem || len(q.w) >= 4 && strings.HasPrefix(w.w, q.w)
}

func wordFinds(q, w string) bool {
	return searchTerm{w: q, stem: stem(q)}.finds(searchTerm{w: w, stem: stem(w)})
}

// searchHit is a ticket that holds some of the words: for each word, the part it was found in and where.
type searchHit struct {
	t            *Ticket
	in           []*searchField
	at           []int
	cover, score float64
}

func ticketSearch(e *Env, r *Repo, args []string) int {
	const usage = "ticket search [--limit N] <words>...   (the tickets about these words, in any state, best first)"
	limit := 10
	var words []string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--limit":
			n := 0
			if i+1 < len(args) {
				n, _ = strconv.Atoi(args[i+1])
			}
			if n < 1 {
				return e.usage(usage)
			}
			limit = n
			i++
		case strings.HasPrefix(args[i], "--"):
			return e.usage(usage)
		default:
			words = append(words, args[i])
		}
	}
	ts := r.all()
	kept, worth := searchTickets(ts, strings.Join(words, " "))
	if worth == nil {
		return e.usage(usage)
	}
	if len(kept) == 0 {
		e.say("NONE")
		return 0
	}
	idx := byID(ts)
	for _, h := range kept[:min(limit, len(kept))] {
		e.say("%-10s %-8s p%d %-4s %s%s", h.t.ID, shown(h.t, idx), prio(h.t), h.t.Milestone, h.t.Title, h.why(worth))
	}
	if more := len(kept) - limit; more > 0 {
		e.say("MORE %d not shown: add a word or --limit N", more)
	}
	return 0
}

// searchTickets ranks ts for the words of query, as ticket search and the board's search show them: the tickets worth
// listing, best first, and each word's worth (for why). Both are nil when query has no words.
func searchTickets(ts []*Ticket, query string) ([]*searchHit, []float64) {
	var q []searchTerm
	for _, w := range searchTerms(query) {
		if !slices.ContainsFunc(q, func(t searchTerm) bool { return t.stem == w.stem }) {
			q = append(q, w)
		}
	}
	if len(q) == 0 {
		return nil, nil
	}

	holds := make([]float64, len(q)) // how many tickets hold each word
	var hits []*searchHit
	for _, t := range ts {
		h := &searchHit{t: t, in: make([]*searchField, len(q)), at: make([]int, len(q))}
		found := false
		for _, f := range searchFields(t) {
			for _, w := range searchTerms(f.text) {
				for i := range q {
					if h.in[i] == nil && q[i].finds(w) {
						h.in[i], h.at[i], found = &f, w.at, true
						holds[i]++
					}
				}
			}
		}
		if found {
			hits = append(hits, h)
		}
	}

	// A word's worth falls with the number of tickets that hold it: one in every ticket is worth next to nothing.
	worth := make([]float64, len(q))
	for i, n := range holds {
		worth[i] = math.Log(1 + (float64(len(ts))-n+0.5)/(n+0.5))
	}
	best, whole := 0.0, 0.0
	for _, w := range worth {
		whole += w
	}
	for _, h := range hits {
		for i, f := range h.in {
			if f != nil {
				h.cover += worth[i]
				h.score += worth[i] * f.weight
			}
		}
		best = math.Max(best, h.cover)
	}
	kept := hits[:0]
	for _, h := range hits {
		if h.cover >= best/2 && h.cover >= whole/4 {
			kept = append(kept, h)
		}
	}
	over := func(t *Ticket) bool { return t.State == Landed || t.State == Cancelled }
	sort.SliceStable(kept, func(i, j int) bool {
		a, b := kept[i], kept[j]
		switch {
		case a.score != b.score:
			return a.score > b.score
		case over(a.t) != over(b.t):
			return over(b.t) // work still to do before work that is over
		case !a.t.Updated.Equal(b.t.Updated):
			return a.t.Updated.After(b.t.Updated)
		}
		return a.t.ID < b.t.ID
	})
	return kept, worth
}

// why shows the text around the most telling word that the title does not hold, so the agent can judge the ticket
// without opening it.
func (h *searchHit) why(worth []float64) string {
	if name, text := h.whyParts(worth); name != "" {
		return " | " + name + ": " + text
	}
	return ""
}

// whyParts is why's part of the ticket and its text; "" when the title holds every word found.
func (h *searchHit) whyParts(worth []float64) (string, string) {
	pick := -1
	for i, f := range h.in {
		if f != nil && f.name != "title" && (pick < 0 || worth[i] > worth[pick]) {
			pick = i
		}
	}
	if pick < 0 {
		return "", ""
	}
	return h.in[pick].name, around(h.in[pick].text, h.at[pick])
}

// searchResult is one ticket the board's search lists: its key ("repo/id" under All projects) and why's parts.
type searchResult struct {
	ID    string  `json:"id"`
	Field string  `json:"field,omitempty"`
	Text  string  `json:"text,omitempty"`
	Score float64 `json:"score,omitempty"` // how well it matches: All projects merges every project's list by it
}

// serveSearch is ticket search for the board: the tickets about q, best first, at most 50 and how many more. Under
// All projects each repository is ranked on its own and the lists are merged by score.
func serveSearch(w http.ResponseWriter, req *http.Request) {
	const limit = 50
	q, want := req.URL.Query().Get("q"), req.URL.Query().Get("repo")
	out := []searchResult{}
	add := func(r *Repo, key string) {
		hits, worth := searchTickets(r.all(), q)
		for _, h := range hits {
			f, t := h.whyParts(worth)
			out = append(out, searchResult{ID: key + h.t.ID, Field: f, Text: t, Score: h.score})
		}
	}
	r, names, err := repoByName(want)
	switch {
	case want == allRepos:
		for _, n := range names {
			if r, _, err := repoByName(n); err == nil {
				if a, away := r.away(); away { // built on another machine: its tickets are there
					out = append(out, r.awaySearch(a, q, n+"/")...)
					continue
				}
				add(r, n+"/")
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	case err == nil:
		add(r, "")
	}
	more := max(0, len(out)-limit)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"hits": out[:len(out)-more], "more": more})
}

// around is the text near the word at byte at, on one line: about 30 characters before it and 50 from it on, cut
// between words.
func around(s string, at int) string {
	for at > 0 && !unicode.IsSpace(rune(s[at-1])) {
		at-- // a word inside a path: the whole path
	}
	before, after := strings.Fields(s[:at]), strings.Fields(s[at:])
	i, n := len(before), 0
	for ; i > 0 && n+len(before[i-1]) < 30; i-- {
		n += len(before[i-1]) + 1
	}
	j, n := 0, 0
	for ; j < len(after) && (j == 0 || n+len(after[j]) < 50); j++ {
		n += len(after[j]) + 1
	}
	out := []rune(strings.Join(append(before[i:], after[:j]...), " "))
	cut := j < len(after)
	if len(out) > 100 {
		out, cut = out[:100], true
	}
	text := string(out)
	if i > 0 {
		text = "…" + text
	}
	if cut {
		text += "…"
	}
	return text
}
