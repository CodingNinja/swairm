package app

import "testing"

// nettop's report is read by pid, whatever dots and commas a process name holds; two reports make each process's
// rate, a process new in the second counting all its bytes, and an agent's network adds up over its process tree.
func TestNetworkPerProcess(t *testing.T) {
	got := parseNettop(",bytes_in,bytes_out,\nlaunchd.1,0,0,\nCode Helper (Pl.11493,2048,1024,\nodd.name, with comma.42,10,0,\nbroken line\n")
	if got[11493] != 3072 || got[42] != 10 || got[1] != 0 || len(got) != 3 {
		t.Fatalf("parsed %v", got)
	}
	s := netRates(map[int]int64{100: 1024, 200: 5000}, map[int]int64{100: 1024 + 10*1024, 200: 100, 300: 2048}, 2)
	if s.kbs[100] != 5 || s.kbs[200] != 100.0/1024/2 || s.kbs[300] != 1 {
		t.Fatalf("rates %v", s.kbs)
	}
	p := &procTable{cpu: map[int]float64{100: 1, 110: 1, 200: 1}, kb: map[int]float64{}, kids: map[int][]int{100: {110}},
		group: map[int][]int{}, net: map[int]float64{100: 5, 110: 7, 200: 11}}
	if _, _, kbs, ok := p.usage(100); !ok || kbs != 12 {
		t.Fatalf("agent tree network %d KB/s, want 12", kbs)
	}
}
