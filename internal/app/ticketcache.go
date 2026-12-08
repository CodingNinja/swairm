package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

// The daemon reads every ticket several times a second (Repo.all: claiming, the lanes, the board, the summaries),
// and a repository keeps every ticket it ever had. Decoding them all each time cost the daemon most of a core, so
// each decoded ticket is kept, keyed by its file, and decoded again only when the file's size or modification time
// changes.
//
// A file read within racyWindow of its modification time is decoded again on every read until it is not: a second
// write inside one timestamp tick can keep both the size and the time (git's "racy" rule). Every ticket is written
// as a new file and a rename (writeJSON), so a change shows as a new time.
const racyWindow = 2 * time.Second

type cachedTicket struct {
	size int64
	mod  time.Time
	racy bool
	t    *Ticket
}

var ticketCache = struct {
	sync.Mutex
	dirs map[string]map[string]cachedTicket // tickets directory -> file name -> ticket
}{dirs: map[string]map[string]cachedTicket{}}

// all is every ticket, in file name order. Each is the caller's own copy: changing it changes nothing kept.
func (r *Repo) all() []*Ticket {
	dir := r.p("tickets")
	es, _ := os.ReadDir(dir)
	ticketCache.Lock()
	old := ticketCache.dirs[dir]
	ticketCache.Unlock()
	fresh := make(map[string]cachedTicket, len(es)/2+1)
	var ts []*Ticket
	for _, e := range es {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue // removed since the directory was read
		}
		c, ok := old[name]
		if !ok || c.racy || c.size != info.Size() || !c.mod.Equal(info.ModTime()) {
			var t Ticket
			if readJSON(filepath.Join(dir, name), &t) != nil {
				continue
			}
			c = cachedTicket{info.Size(), info.ModTime(), time.Since(info.ModTime()) < racyWindow, &t}
		}
		fresh[name] = c
		ts = append(ts, cloneTicket(c.t))
	}
	ticketCache.Lock()
	ticketCache.dirs[dir] = fresh
	ticketCache.Unlock()
	return ts
}

// cloneTicket is a deep copy of a ticket. It copies by reflection, so a field added to Ticket is copied without
// being named here.
func cloneTicket(t *Ticket) *Ticket {
	c := *t
	deepen(reflect.ValueOf(&c).Elem())
	return &c
}

// deepen gives v its own copy of every slice, map and pointer it reaches through settable fields. Unexported
// fields (time.Time's location among them) keep what the value copy gave them.
func deepen(v reflect.Value) {
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if f := v.Field(i); f.CanSet() {
				deepen(f)
			}
		}
	case reflect.Slice:
		if v.IsNil() {
			return
		}
		n := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(n, v)
		if !flat(v.Type().Elem()) {
			for i := 0; i < n.Len(); i++ {
				deepen(n.Index(i))
			}
		}
		v.Set(n)
	case reflect.Map:
		if v.IsNil() {
			return
		}
		n := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			val := reflect.New(v.Type().Elem()).Elem()
			val.Set(it.Value())
			deepen(val)
			n.SetMapIndex(it.Key(), val)
		}
		v.Set(n)
	case reflect.Pointer:
		if v.IsNil() {
			return
		}
		n := reflect.New(v.Type().Elem())
		n.Elem().Set(v.Elem())
		deepen(n.Elem())
		v.Set(n)
	}
}

// flat reports a type with nothing in it to copy beyond its value: numbers, booleans and strings.
func flat(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Bool, reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return true
	}
	return false
}
