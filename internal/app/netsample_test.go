package app

import (
	"testing"
	"time"
)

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

// A card's network is a running total: a child that ended still counts, a reused pid adds to it, and without
// nettop there is none.
func TestNetworkTotal(t *testing.T) {
	at := time.Now()
	snap := func(kids []int, b map[int]int64) *procTable {
		p := &procTable{cpu: map[int]float64{}, kb: map[int]float64{}, kids: map[int][]int{100: kids}, group: map[int][]int{}, netB: b, at: at}
		p.cpu[100] = 0
		for _, k := range kids {
			p.cpu[k] = 0
		}
		at = at.Add(15 * time.Second)
		return p
	}
	key := t.Name()
	if kb, _ := snap([]int{110}, map[int]int64{100: 1024, 110: 10 << 20}).netTotal(key, 100); kb != 1+10<<10 {
		t.Fatalf("first total %d KB", kb)
	}
	// The download (110) ended; the agent sent 1 KB more.
	if kb, _ := snap(nil, map[int]int64{100: 2048}).netTotal(key, 100); kb != 2+10<<10 {
		t.Fatalf("total after a child ended %d KB, want it kept", kb)
	}
	// 110 again, a new process with a smaller count: both count.
	if kb, _ := snap([]int{110}, map[int]int64{100: 2048, 110: 1024}).netTotal(key, 100); kb != 3+10<<10 {
		t.Fatalf("total with a reused pid %d KB", kb)
	}
	if _, ok := (&procTable{}).netTotal(key, 100); ok {
		t.Fatal("a total without nettop")
	}
}
